package redisdriver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"

	"lemmego.org/tasker"
)

type Config struct {
	Addr      string
	Password  string
	DB        int
	PoolSize  int
	KeyPrefix string
}

func DefaultConfig() Config {
	return Config{Addr: "localhost:6379", KeyPrefix: "tasker:"}
}

type Driver struct {
	client *redis.Client
	config Config
}

func NewDriver(cfg Config) (*Driver, error) {
	client := redis.NewClient(&redis.Options{
		Addr: cfg.Addr, Password: cfg.Password, DB: cfg.DB, PoolSize: cfg.PoolSize,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("failed to connect to Redis: %w", err)
	}
	return &Driver{client: client, config: cfg}, nil
}

func (d *Driver) key(suffix string) string       { return d.config.KeyPrefix + suffix }
func (d *Driver) Ping(ctx context.Context) error { return d.client.Ping(ctx).Err() }
func (d *Driver) Close() error                   { return d.client.Close() }

// luaEncode is the prelude every script that writes a job or a node back to
// Redis is built from. Lua has one table type, so cjson cannot tell an empty
// array from an empty object and encodes `{}` for both — which means a job
// does not survive a round trip through a script unless something intervenes.
// Two ways that bit: the retry script assigns `job.errors = {}` to clear the
// attempt history, and *any* script re-encodes a `"tags":[]` written by Go as
// `"tags":{}`. Either way the field comes back as an object where Go expects a
// slice, so the job can never be decoded again — and because the dashboard
// decodes the whole hash at once, one retried job took down the jobs list, the
// queue stats and every claim from that queue with it.
//
// So an empty list is emptied to null instead, which Go reads back as a nil
// slice and the existing wire format already carries for a job with no tags.
// Every list-valued field has to be named here; miniredis encodes an empty
// table as `[]`, so no test in this package can catch one that is missed.
const luaEncode = `
local function tasker_list(value)
  if value == nil or value == cjson.null then return cjson.null end
  if type(value) == 'table' and next(value) == nil then return cjson.null end
  return value
end
local function tasker_encode_job(job)
  job.errors = tasker_list(job.errors)
  job.tags = tasker_list(job.tags)
  job.attempted_by = tasker_list(job.attempted_by)
  return cjson.encode(job)
end
-- tasker_release_lock deletes the lock a job was queued holding
-- (tasker.ReleaseLockWhenDone), if its owner still holds it, for a job
-- finished without a worker: cancelled, or reaped at its last attempt.
local function tasker_release_lock(job, prefix)
  local meta = job.metadata
  if type(meta) ~= 'table' then return end
  local key = meta['tasker.release_lock']
  local owner = meta['tasker.release_lock_owner']
  if type(key) ~= 'string' or key == '' or type(owner) ~= 'string' then return end
  if redis.call('GET', prefix .. key) == owner then redis.call('DEL', prefix .. key) end
end
local function tasker_encode_node(node)
  node.queues = tasker_list(node.queues)
  return cjson.encode(node)
end
-- tasker_fenced reports whether job is running under the lease node/attempt.
-- An empty node is an unfenced call, which holds any job.
local function tasker_fenced(job, node, attempt)
  if node == nil or node == '' then return true end
  return job.state == 'running' and job.node_id == node
    and (tonumber(job.attempt) or 0) == tonumber(attempt)
end
`

var enqueueScript = redis.NewScript(luaEncode + `
local seen = {}
for i = 1, #ARGV, 4 do
  local uuid = ARGV[i]
  if uuid == '' or seen[uuid] or redis.call('HEXISTS', KEYS[2], uuid) == 1 then
    return redis.error_reply('TASKER_DUPLICATE_UUID')
  end
  seen[uuid] = true
end
local result = {}
for i = 1, #ARGV, 4 do
  local id = redis.call('INCR', KEYS[1])
  local job = cjson.decode(ARGV[i + 1])
  job.id = id
  redis.call('HSET', KEYS[2], ARGV[i], tostring(id))
  redis.call('HSET', KEYS[3], tostring(id), tasker_encode_job(job))
  redis.call('ZADD', KEYS[4], id, tostring(id))
  redis.call('ZADD', KEYS[5], ARGV[i + 2], tostring(id))
  if job.state == 'available' or job.state == 'scheduled' or job.state == 'retryable' then
    redis.call('ZADD', KEYS[6] .. job.queue, ARGV[i + 3], tostring(id))
  end
  result[#result + 1] = id
end
return result
`)

func (d *Driver) Enqueue(ctx context.Context, job *tasker.JobRow) error {
	return d.EnqueueBatch(ctx, []*tasker.JobRow{job})
}

func (d *Driver) EnqueueBatch(ctx context.Context, jobs []*tasker.JobRow) error {
	if len(jobs) == 0 {
		return nil
	}
	args := make([]interface{}, 0, len(jobs)*4)
	for _, job := range jobs {
		if job == nil {
			return fmt.Errorf("redis driver: nil job")
		}
		encoded, err := json.Marshal(job)
		if err != nil {
			return fmt.Errorf("encode job: %w", err)
		}
		args = append(args, job.UUID, encoded, unixMicros(job.CreatedAt), unixMicros(job.ScheduledAt))
	}
	keys := []string{d.key("job:id"), d.key("job:uuids"), d.key("jobs"), d.key("job:ids"), d.key("job:created"), d.key("job:due:")}
	result, err := enqueueScript.Run(ctx, d.client, keys, args...).Result()
	if err != nil {
		if strings.Contains(err.Error(), "TASKER_DUPLICATE_UUID") {
			return tasker.ErrJobAlreadyExists
		}
		return err
	}
	ids, ok := result.([]interface{})
	if !ok || len(ids) != len(jobs) {
		return fmt.Errorf("redis driver: invalid enqueue result")
	}
	for i, raw := range ids {
		id, err := redisInt(raw)
		if err != nil {
			return err
		}
		jobs[i].ID = tasker.JobID(id)
	}
	return nil
}

var claimScript = redis.NewScript(luaEncode + `
local due = redis.call('ZRANGEBYSCORE', KEYS[2], '-inf', ARGV[1], 'WITHSCORES')
local candidates = {}
for i = 1, #due, 2 do
  local raw = redis.call('HGET', KEYS[1], due[i])
  if raw then
    local job = cjson.decode(raw)
    if (job.state == 'available' or job.state == 'scheduled' or job.state == 'retryable')
        and (tonumber(job.attempt) or 0) < (tonumber(job.max_attempts) or 0) then
	  candidates[#candidates + 1] = {id=due[i], score=tonumber(due[i + 1]), job=job}
	else
      redis.call('ZREM', KEYS[2], due[i])
    end
  else
    redis.call('ZREM', KEYS[2], due[i])
  end
end
table.sort(candidates, function(a, b)
  local ap = tonumber(a.job.priority) or 0
  local bp = tonumber(b.job.priority) or 0
  if ap ~= bp then return ap > bp end
  if a.score ~= b.score then return a.score < b.score end
  return tonumber(a.id) < tonumber(b.id)
end)
local result = {}
local maximum = tonumber(ARGV[2])
for i = 1, math.min(maximum, #candidates) do
  local item = candidates[i]
  local job = item.job
  job.state = 'running'
  job.attempt = (tonumber(job.attempt) or 0) + 1
  job.attempted_at = ARGV[3]
  if job.started_at == nil or job.started_at == cjson.null then job.started_at = ARGV[3] end
  job.node_id = ARGV[4]
  if job.attempted_by == nil or job.attempted_by == cjson.null then job.attempted_by = {} end
  if #job.attempted_by >= 50 then table.remove(job.attempted_by, 1) end
  job.attempted_by[#job.attempted_by + 1] = ARGV[4]
  local encoded = tasker_encode_job(job)
  redis.call('HSET', KEYS[1], item.id, encoded)
  redis.call('ZREM', KEYS[2], item.id)
  redis.call('ZADD', KEYS[3], ARGV[1], item.id)
  result[#result + 1] = encoded
end
return result
`)

func (d *Driver) Claim(ctx context.Context, queue tasker.QueueName, nodeID tasker.NodeID, max int) ([]*tasker.JobRow, error) {
	if max <= 0 {
		return []*tasker.JobRow{}, nil
	}
	now := time.Now()
	result, err := claimScript.Run(ctx, d.client,
		[]string{d.key("jobs"), d.key("job:due:" + string(queue)), d.key("job:running")},
		unixMicros(now), max, formatTime(now), string(nodeID)).StringSlice()
	if err != nil {
		return nil, err
	}
	return decodeJobs(result)
}

var finishScript = redis.NewScript(luaEncode + `
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if not raw then return 0 end
local job = cjson.decode(raw)
if not tasker_fenced(job, ARGV[4], ARGV[5]) then return -1 end
if job.state ~= 'running' then return 0 end
job.state = 'completed'
job.output = ARGV[2]
job.completed_at = ARGV[3]
job.finalized_at = ARGV[3]
redis.call('HSET', KEYS[1], ARGV[1], tasker_encode_job(job))
redis.call('ZREM', KEYS[2], ARGV[1])
return 1
`)

func (d *Driver) Complete(ctx context.Context, id tasker.JobID, output []byte) error {
	return d.complete(ctx, id, nil, output)
}

// CompleteLeased is Complete, refused with tasker.ErrJobNotClaimed unless
// the job is still running under lease.
func (d *Driver) CompleteLeased(ctx context.Context, lease tasker.Lease, output []byte) error {
	return d.complete(ctx, lease.JobID, &lease, output)
}

func (d *Driver) complete(ctx context.Context, id tasker.JobID, lease *tasker.Lease, output []byte) error {
	now := time.Now()
	encodedOutput, _ := json.Marshal(output)
	var outputValue interface{}
	_ = json.Unmarshal(encodedOutput, &outputValue)
	// cjson expects the base64 JSON representation produced by Go's []byte encoder.
	outputString, _ := outputValue.(string)
	node, attempt := fence(lease)
	n, err := finishScript.Run(ctx, d.client, []string{d.key("jobs"), d.key("job:running")}, uint64(id), outputString, formatTime(now), node, attempt).Int()
	return outcome(n, err)
}

// fence is a lease as script arguments; no lease is an unfenced call.
func fence(lease *tasker.Lease) (string, int) {
	if lease == nil {
		return "", 0
	}
	return string(lease.NodeID), lease.Attempt
}

// outcome is a transition script's answer as an error: 1 done, 0 no such job
// in a state it applies to, -1 the job is not running under the lease.
func outcome(n int, err error) error {
	switch {
	case err != nil:
		return err
	case n == 0:
		return tasker.ErrJobNotFound
	case n < 0:
		return tasker.ErrJobNotClaimed
	}
	return nil
}

var failScript = redis.NewScript(luaEncode + `
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if not raw then return 0 end
local job = cjson.decode(raw)
if not tasker_fenced(job, ARGV[4], ARGV[5]) then return -1 end
if job.state ~= 'running' and job.state ~= 'retryable' then return 0 end
job.state = 'failed'
if job.errors == nil or job.errors == cjson.null then job.errors = {} end
local failure = cjson.decode(ARGV[2])
failure.attempt = tonumber(job.attempt) or 0
job.errors[#job.errors + 1] = failure
job.completed_at = ARGV[3]
job.finalized_at = ARGV[3]
redis.call('HSET', KEYS[1], ARGV[1], tasker_encode_job(job))
redis.call('ZREM', KEYS[2], ARGV[1])
redis.call('ZREM', KEYS[3] .. job.queue, ARGV[1])
return 1
`)

func (d *Driver) Fail(ctx context.Context, id tasker.JobID, jobErr error) error {
	return d.fail(ctx, id, nil, jobErr)
}

// FailLeased is Fail, refused with tasker.ErrJobNotClaimed unless the job is
// still running under lease.
func (d *Driver) FailLeased(ctx context.Context, lease tasker.Lease, jobErr error) error {
	return d.fail(ctx, lease.JobID, &lease, jobErr)
}

func (d *Driver) fail(ctx context.Context, id tasker.JobID, lease *tasker.Lease, jobErr error) error {
	if jobErr == nil {
		jobErr = fmt.Errorf("job failed")
	}
	now := time.Now()
	entry, _ := json.Marshal(tasker.AttemptError{Error: jobErr.Error(), Timestamp: now})
	node, attempt := fence(lease)
	n, err := failScript.Run(ctx, d.client,
		[]string{d.key("jobs"), d.key("job:running"), d.key("job:due:")},
		uint64(id), entry, formatTime(now), node, attempt).Int()
	return outcome(n, err)
}

var scheduleRetryScript = redis.NewScript(luaEncode + `
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if not raw then return 0 end
local job = cjson.decode(raw)
if not tasker_fenced(job, ARGV[5], ARGV[6]) then return -1 end
if job.state ~= 'running' then return 0 end
job.state = 'retryable'
job.scheduled_at = ARGV[2]
job.node_id = ''
job.attempted_at = cjson.null
job.started_at = cjson.null
job.completed_at = cjson.null
job.finalized_at = cjson.null
job.output = cjson.null
if job.errors == nil or job.errors == cjson.null then job.errors = {} end
local failure = cjson.decode(ARGV[3])
failure.attempt = tonumber(job.attempt) or 0
job.errors[#job.errors + 1] = failure
redis.call('HSET', KEYS[1], ARGV[1], tasker_encode_job(job))
redis.call('ZREM', KEYS[2], ARGV[1])
redis.call('ZADD', KEYS[3] .. job.queue, ARGV[4], ARGV[1])
return 1
`)

func (d *Driver) ScheduleRetry(ctx context.Context, id tasker.JobID, jobErr error, scheduledAt time.Time) error {
	return d.scheduleRetry(ctx, id, nil, jobErr, scheduledAt)
}

// ScheduleRetryLeased is ScheduleRetry, refused with
// tasker.ErrJobNotClaimed unless the job is still running under lease.
func (d *Driver) ScheduleRetryLeased(ctx context.Context, lease tasker.Lease, jobErr error, scheduledAt time.Time) error {
	return d.scheduleRetry(ctx, lease.JobID, &lease, jobErr, scheduledAt)
}

func (d *Driver) scheduleRetry(ctx context.Context, id tasker.JobID, lease *tasker.Lease, jobErr error, scheduledAt time.Time) error {
	if jobErr == nil {
		jobErr = fmt.Errorf("job failed")
	}
	entry, err := json.Marshal(tasker.AttemptError{Error: jobErr.Error(), Timestamp: time.Now()})
	if err != nil {
		return err
	}
	node, attempt := fence(lease)
	n, err := scheduleRetryScript.Run(ctx, d.client,
		[]string{d.key("jobs"), d.key("job:running"), d.key("job:due:")},
		uint64(id), formatTime(scheduledAt), entry, unixMicros(scheduledAt), node, attempt).Int()
	return outcome(n, err)
}

// leaseScript renews a running job's lease: its score in the running set is
// the last time its worker reported, and RequeueStale reaps by that score.
// attempted_at carries the same time, so the row says when it last did.
var leaseScript = redis.NewScript(luaEncode + `
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if not raw then return 0 end
local job = cjson.decode(raw)
if not tasker_fenced(job, ARGV[2], ARGV[3]) then return -1 end
job.attempted_at = ARGV[4]
redis.call('HSET', KEYS[1], ARGV[1], tasker_encode_job(job))
redis.call('ZADD', KEYS[2], ARGV[5], ARGV[1])
return 1
`)

// RenewLease records that the worker holding lease is still running the job,
// so RequeueStale leaves it alone for another timeout. It answers
// tasker.ErrJobNotClaimed once the job is no longer running under lease.
func (d *Driver) RenewLease(ctx context.Context, lease tasker.Lease) error {
	now := time.Now()
	n, err := leaseScript.Run(ctx, d.client,
		[]string{d.key("jobs"), d.key("job:running")},
		uint64(lease.JobID), string(lease.NodeID), lease.Attempt, formatTime(now), unixMicros(now)).Int()
	return outcome(n, err)
}

// releaseScript puts back a job that did not run, uncounting its attempt.
var releaseScript = redis.NewScript(luaEncode + `
local raw = redis.call('HGET', KEYS[1], ARGV[1])
if not raw then return 0 end
local job = cjson.decode(raw)
if not tasker_fenced(job, ARGV[2], ARGV[3]) then return -1 end
job.state = 'scheduled'
job.attempt = math.max((tonumber(job.attempt) or 0) - 1, 0)
job.node_id = ''
job.scheduled_at = ARGV[4]
job.attempted_at = cjson.null
redis.call('HSET', KEYS[1], ARGV[1], tasker_encode_job(job))
redis.call('ZREM', KEYS[2], ARGV[1])
redis.call('ZADD', KEYS[3] .. job.queue, ARGV[5], ARGV[1])
return 1
`)

// ReleaseLeased puts a job that did not run back on its queue for
// scheduledAt, without counting the attempt its claim took.
func (d *Driver) ReleaseLeased(ctx context.Context, lease tasker.Lease, scheduledAt time.Time) error {
	n, err := releaseScript.Run(ctx, d.client,
		[]string{d.key("jobs"), d.key("job:running"), d.key("job:due:")},
		uint64(lease.JobID), string(lease.NodeID), lease.Attempt, formatTime(scheduledAt), unixMicros(scheduledAt)).Int()
	return outcome(n, err)
}

var retryScript = redis.NewScript(luaEncode + `
local allowed = {failed=true, completed=true, cancelled=true, retryable=true}
local jobs = {}
for i = 2, #ARGV - 1 do
  local raw = redis.call('HGET', KEYS[1], ARGV[i])
  if not raw then return redis.error_reply('TASKER_JOB_NOT_FOUND') end
  local job = cjson.decode(raw)
  if not allowed[job.state] then return redis.error_reply('TASKER_INVALID_TRANSITION') end
  jobs[#jobs + 1] = {id=ARGV[i], job=job}
end
for _, item in ipairs(jobs) do
  local job = item.job
  job.state = 'available'
  job.scheduled_at = ARGV[1]
  job.node_id = ''
  job.attempt = 0
  job.errors = {}
  job.started_at = cjson.null
  job.attempted_at = cjson.null
  job.completed_at = cjson.null
  job.finalized_at = cjson.null
  job.output = cjson.null
  redis.call('HSET', KEYS[1], item.id, tasker_encode_job(job))
  redis.call('ZADD', KEYS[2] .. job.queue, ARGV[#ARGV], item.id)
  redis.call('ZREM', KEYS[3], item.id)
end
return #jobs
`)

func (d *Driver) Retry(ctx context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	if err := d.retryBatch(ctx, []tasker.JobID{id}); err != nil {
		return nil, err
	}
	return d.GetByID(ctx, id)
}

func (d *Driver) RetryBatch(ctx context.Context, ids []tasker.JobID) error {
	return d.retryBatch(ctx, ids)
}

func (d *Driver) retryBatch(ctx context.Context, ids []tasker.JobID) error {
	if len(ids) == 0 {
		return nil
	}
	now := time.Now()
	args := []interface{}{formatTime(now)}
	for _, id := range ids {
		args = append(args, uint64(id))
	}
	args = append(args, unixMicros(now))
	err := retryScript.Run(ctx, d.client, []string{d.key("jobs"), d.key("job:due:"), d.key("job:running")}, args...).Err()
	return transitionError(err)
}

var cancelScript = redis.NewScript(luaEncode + `
local allowed = {available=true, pending=true, scheduled=true, retryable=true}
local jobs = {}
for i = 2, #ARGV do
  local raw = redis.call('HGET', KEYS[1], ARGV[i])
  if not raw then return redis.error_reply('TASKER_JOB_NOT_FOUND') end
  local job = cjson.decode(raw)
  if not allowed[job.state] then return redis.error_reply('TASKER_INVALID_TRANSITION') end
  jobs[#jobs + 1] = {id=ARGV[i], job=job}
end
for _, item in ipairs(jobs) do
  item.job.state = 'cancelled'
  item.job.finalized_at = ARGV[1]
  redis.call('HSET', KEYS[1], item.id, tasker_encode_job(item.job))
  redis.call('ZREM', KEYS[2] .. item.job.queue, item.id)
  tasker_release_lock(item.job, KEYS[3])
end
return #jobs
`)

// Cancel cancels a job that has not started, and in the same script deletes
// the lock it was queued holding (tasker.ReleaseLockWhenDone — a
// WithoutOverlapping task's), which no worker will now release.
func (d *Driver) Cancel(ctx context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	if err := d.cancelBatch(ctx, []tasker.JobID{id}); err != nil {
		return nil, err
	}
	return d.GetByID(ctx, id)
}

func (d *Driver) CancelBatch(ctx context.Context, ids []tasker.JobID) error {
	return d.cancelBatch(ctx, ids)
}

func (d *Driver) cancelBatch(ctx context.Context, ids []tasker.JobID) error {
	if len(ids) == 0 {
		return nil
	}
	args := []interface{}{formatTime(time.Now())}
	for _, id := range ids {
		args = append(args, uint64(id))
	}
	err := cancelScript.Run(ctx, d.client, []string{d.key("jobs"), d.key("job:due:"), d.key("lock:")}, args...).Err()
	return transitionError(err)
}

func (d *Driver) GetByID(ctx context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	raw, err := d.client.HGet(ctx, d.key("jobs"), fmt.Sprint(uint64(id))).Result()
	if err == redis.Nil {
		return nil, tasker.ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodeJob(raw)
}

func (d *Driver) QueryJobs(ctx context.Context, filter tasker.JobFilter) ([]*tasker.JobRow, int64, error) {
	values, err := d.client.HVals(ctx, d.key("jobs")).Result()
	if err != nil {
		return nil, 0, err
	}
	jobs, err := decodeJobs(values)
	if err != nil {
		return nil, 0, err
	}
	filtered := jobs[:0]
	for _, job := range jobs {
		if matchesFilter(job, filter) {
			filtered = append(filtered, job)
		}
	}
	total := int64(len(filtered))
	sortJobs(filtered, filter.OrderBy, filter.Order)
	limit, offset := filter.Limit, filter.Offset
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(filtered) {
		return []*tasker.JobRow{}, total, nil
	}
	end := offset + limit
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[offset:end], total, nil
}

func (d *Driver) QueueStats(ctx context.Context, queue tasker.QueueName) (*tasker.QueueStats, error) {
	jobs, err := d.allJobs(ctx)
	if err != nil {
		return nil, err
	}
	stats := &tasker.QueueStats{Queue: queue}
	now := time.Now()
	var runtimes, waits float64
	var runtimeCount, waitCount int64
	for _, job := range jobs {
		if job.Queue != queue {
			continue
		}
		switch job.State {
		case tasker.StateAvailable:
			stats.Available++
		case tasker.StateRunning:
			stats.Running++
		case tasker.StateCompleted:
			stats.Completed++
		case tasker.StateFailed:
			stats.Failed++
		case tasker.StateRetryable:
			stats.Retryable++
		case tasker.StateScheduled, tasker.StatePending:
			stats.Scheduled++
		}
		if job.StartedAt != nil {
			waits += float64(job.StartedAt.Sub(job.CreatedAt).Milliseconds())
			waitCount++
		}
		if job.StartedAt != nil && job.CompletedAt != nil {
			runtimes += float64(job.CompletedAt.Sub(*job.StartedAt).Milliseconds())
			runtimeCount++
		}
		if job.CreatedAt.After(now.Add(-time.Minute)) {
			stats.ThroughputPerMin++
		}
	}
	if runtimeCount > 0 {
		stats.AvgRuntimeMs = runtimes / float64(runtimeCount)
	}
	if waitCount > 0 {
		stats.WaitTimeMs = waits / float64(waitCount)
	}
	return stats, nil
}

func (d *Driver) GlobalStats(ctx context.Context) (*tasker.GlobalStats, error) {
	jobs, err := d.allJobs(ctx)
	if err != nil {
		return nil, err
	}
	stats := &tasker.GlobalStats{Status: "running"}
	now := time.Now()
	for _, job := range jobs {
		if job.CreatedAt.After(now.Add(-time.Hour)) {
			stats.RecentJobs++
		}
		if job.State == tasker.StateFailed {
			stats.FailedJobs++
		}
		if job.FinalizedAt != nil && job.FinalizedAt.After(now.Add(-time.Minute)) && (job.State == tasker.StateCompleted || job.State == tasker.StateFailed) {
			stats.JobsPerMinute++
		}
	}

	// Live nodes, not busy ones.
	//
	// This counted distinct node ids over jobs in the running state, so a
	// worker that was up and idle — which is what a healthy worker is almost
	// all the time — counted zero, and a dashboard reading it said "no
	// worker is reporting" above a table listing that worker. The node
	// registry is the thing that knows, and ListNodes already reads it.
	nodes, err := d.ListNodes(ctx)
	if err != nil {
		// Not fatal: the job figures above are already read and are worth
		// more than this one. Zero reads as "no workers", which is what a
		// failed read means anyway.
		stats.Processes = 0
		return stats, nil
	}
	stats.Processes = len(nodes)
	return stats, nil
}

func (d *Driver) JobStats(ctx context.Context, kind string) (*tasker.JobTypeStats, error) {
	jobs, err := d.allJobs(ctx)
	if err != nil {
		return nil, err
	}
	stats := &tasker.JobTypeStats{Kind: kind}
	now := time.Now()
	var runtime float64
	for _, job := range jobs {
		if job.Kind != kind {
			continue
		}
		stats.TotalCount++
		if job.State == tasker.StateFailed {
			stats.FailedCount++
		}
		if job.CreatedAt.After(now.Add(-time.Minute)) {
			stats.Throughput++
		}
		if job.StartedAt != nil && job.CompletedAt != nil {
			runtime += float64(job.CompletedAt.Sub(*job.StartedAt).Milliseconds())
			stats.Samples++
		}
	}
	if stats.Samples > 0 {
		stats.AvgRuntimeMs = runtime / float64(stats.Samples)
	}
	return stats, nil
}

var registerNodeScript = redis.NewScript(`
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
redis.call('SADD', KEYS[2], ARGV[3])
return 1
`)

func (d *Driver) RegisterNode(ctx context.Context, node tasker.NodeInfo, ttl time.Duration) error {
	node.LastHeartbeat = time.Now()
	raw, err := json.Marshal(node)
	if err != nil {
		return err
	}
	return registerNodeScript.Run(ctx, d.client,
		[]string{d.key("node:" + string(node.ID)), d.key("nodes")}, raw, ttlMillis(ttl), string(node.ID)).Err()
}

func (d *Driver) DeregisterNode(ctx context.Context, nodeID tasker.NodeID) error {
	pipe := d.client.TxPipeline()
	pipe.Del(ctx, d.key("node:"+string(nodeID)))
	pipe.SRem(ctx, d.key("nodes"), string(nodeID))
	_, err := pipe.Exec(ctx)
	return err
}

var heartbeatScript = redis.NewScript(luaEncode + `
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local node = cjson.decode(raw)
node.last_heartbeat = ARGV[1]
redis.call('SET', KEYS[1], tasker_encode_node(node), 'PX', ARGV[2])
return 1
`)

func (d *Driver) Heartbeat(ctx context.Context, nodeID tasker.NodeID, ttl time.Duration) error {
	n, err := heartbeatScript.Run(ctx, d.client, []string{d.key("node:" + string(nodeID))}, formatTime(time.Now()), ttlMillis(ttl)).Int()
	if err != nil {
		return err
	}
	if n == 0 {
		return tasker.ErrNodeNotFound
	}
	return nil
}

func (d *Driver) ListNodes(ctx context.Context) ([]tasker.NodeInfo, error) {
	ids, err := d.client.SMembers(ctx, d.key("nodes")).Result()
	if err != nil {
		return nil, err
	}
	nodes := make([]tasker.NodeInfo, 0, len(ids))
	stale := make([]interface{}, 0)
	for _, id := range ids {
		raw, err := d.client.Get(ctx, d.key("node:"+id)).Result()
		if err == redis.Nil {
			stale = append(stale, id)
			continue
		}
		if err != nil {
			return nil, err
		}
		var node tasker.NodeInfo
		if err := json.Unmarshal([]byte(raw), &node); err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	if len(stale) > 0 {
		_ = d.client.SRem(ctx, d.key("nodes"), stale...).Err()
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].StartedAt.Before(nodes[j].StartedAt) })
	return nodes, nil
}

var renewScript = redis.NewScript(`
local owner = redis.call('GET', KEYS[1])
if not owner then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
  return 1
end
if owner == ARGV[1] then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
  return 1
end
return 0
`)

var ownerDeleteScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end
return 0
`)

func (d *Driver) LeaderElection(ctx context.Context, nodeID tasker.NodeID, ttl time.Duration) (bool, error) {
	n, err := renewScript.Run(ctx, d.client, []string{d.key("leader")}, string(nodeID), ttlMillis(ttl)).Int()
	return n == 1, err
}

func (d *Driver) IsLeader(ctx context.Context, nodeID tasker.NodeID) (bool, error) {
	value, err := d.client.Get(ctx, d.key("leader")).Result()
	if err == redis.Nil {
		return false, nil
	}
	return value == string(nodeID), err
}

func (d *Driver) ResignLeadership(ctx context.Context, nodeID tasker.NodeID) error {
	return ownerDeleteScript.Run(ctx, d.client, []string{d.key("leader")}, string(nodeID)).Err()
}

func (d *Driver) AcquireLock(ctx context.Context, key string, nodeID tasker.NodeID, ttl time.Duration) (bool, error) {
	n, err := renewScript.Run(ctx, d.client, []string{d.key("lock:" + key)}, string(nodeID), ttlMillis(ttl)).Int()
	return n == 1, err
}

func (d *Driver) ReleaseLock(ctx context.Context, key string, nodeID tasker.NodeID) error {
	return ownerDeleteScript.Run(ctx, d.client, []string{d.key("lock:" + key)}, string(nodeID)).Err()
}

// staleScript reaps the running jobs whose lease expired: their score in the
// running set — the claim, then each renewal — is older than the timeout.
// A worker renews the lease of the job it is running, so a job is reaped
// because its worker died or stalled, never because it is long.
//
// One at its last attempt is failed rather than put back: the claim script
// never offers a job whose attempts are used up, so putting it back would
// leave it available, and never run, forever.
var staleScript = redis.NewScript(luaEncode + `
local ids = redis.call('ZRANGEBYSCORE', KEYS[2], '-inf', ARGV[1])
local count = 0
for _, id in ipairs(ids) do
  local raw = redis.call('HGET', KEYS[1], id)
  if raw then
    local job = cjson.decode(raw)
    if job.state == 'running' then
      if (tonumber(job.attempt) or 0) >= (tonumber(job.max_attempts) or 0) then
        job.state = 'failed'
        if job.errors == nil or job.errors == cjson.null then job.errors = {} end
        local failure = cjson.decode(ARGV[4])
        failure.attempt = tonumber(job.attempt) or 0
        job.errors[#job.errors + 1] = failure
        job.node_id = ''
        job.completed_at = ARGV[2]
        job.finalized_at = ARGV[2]
        redis.call('HSET', KEYS[1], id, tasker_encode_job(job))
        redis.call('ZREM', KEYS[3] .. job.queue, id)
        tasker_release_lock(job, KEYS[4])
      else
        job.state = 'available'
        job.node_id = ''
        job.scheduled_at = ARGV[2]
        job.attempted_at = cjson.null
        redis.call('HSET', KEYS[1], id, tasker_encode_job(job))
        redis.call('ZADD', KEYS[3] .. job.queue, ARGV[3], id)
      end
      count = count + 1
    end
  end
  redis.call('ZREM', KEYS[2], id)
end
return count
`)

// RequeueStale puts back every running job whose lease has gone timeout
// without a renewal, failing the ones at their last attempt, and reports how
// many it reaped. A job claimed by a worker that renews its lease is reaped
// only once that worker stops renewing it.
func (d *Driver) RequeueStale(ctx context.Context, timeout time.Duration) (int64, error) {
	now := time.Now()
	entry, err := json.Marshal(tasker.AttemptError{Error: tasker.LeaseExpiredError(timeout).Error(), Timestamp: now})
	if err != nil {
		return 0, err
	}
	return staleScript.Run(ctx, d.client,
		[]string{d.key("jobs"), d.key("job:running"), d.key("job:due:"), d.key("lock:")},
		unixMicros(now.Add(-timeout)), formatTime(now), unixMicros(now), entry).Int64()
}

var pruneScript = redis.NewScript(`
local allowed = {}
for i = 2, #ARGV do allowed[ARGV[i]] = true end
local ids = redis.call('ZRANGEBYSCORE', KEYS[4], '-inf', '(' .. ARGV[1])
local count = 0
for _, id in ipairs(ids) do
  local raw = redis.call('HGET', KEYS[1], id)
  if raw then
    local job = cjson.decode(raw)
    if allowed[job.state] then
      redis.call('HDEL', KEYS[1], id)
      redis.call('HDEL', KEYS[2], job.uuid)
      redis.call('ZREM', KEYS[3], id)
      redis.call('ZREM', KEYS[4], id)
      redis.call('ZREM', KEYS[5], id)
      redis.call('ZREM', KEYS[6] .. job.queue, id)
      count = count + 1
    end
  else
    redis.call('ZREM', KEYS[3], id)
    redis.call('ZREM', KEYS[4], id)
  end
end
return count
`)

func (d *Driver) Prune(ctx context.Context, before time.Time, states []tasker.State) (int64, error) {
	if len(states) == 0 {
		return 0, nil
	}
	args := []interface{}{unixMicros(before)}
	for _, state := range states {
		args = append(args, string(state))
	}
	return pruneScript.Run(ctx, d.client, []string{
		d.key("jobs"), d.key("job:uuids"), d.key("job:ids"), d.key("job:created"), d.key("job:running"), d.key("job:due:"),
	}, args...).Int64()
}

func (d *Driver) allJobs(ctx context.Context) ([]*tasker.JobRow, error) {
	values, err := d.client.HVals(ctx, d.key("jobs")).Result()
	if err != nil {
		return nil, err
	}
	return decodeJobs(values)
}

// storedJob shadows the list-valued fields of a JobRow so a job written
// before luaEncode existed can still be read. Such a job carries `{}` where
// the field has to be a list, and the fields are shadowed rather than fixed up
// in the raw JSON because `"errors":{}` is also a legal substring of a
// recorded error message.
//
// An empty object only ever meant an empty list, so reading it as one cannot
// hide anything — and a job that decodes gets rewritten correctly by its next
// transition, which is what lets a deployment heal its own queue instead of
// needing someone to go and edit Redis by hand.
type storedJob struct {
	tasker.JobRow
	Errors      json.RawMessage `json:"errors"`
	Tags        json.RawMessage `json:"tags"`
	AttemptedBy json.RawMessage `json:"attempted_by"`
}

func decodeJob(raw string) (*tasker.JobRow, error) {
	var stored storedJob
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, fmt.Errorf("decode job: %w", err)
	}
	job := stored.JobRow
	if err := decodeList(stored.Errors, &job.Errors); err != nil {
		return nil, fmt.Errorf("decode job errors: %w", err)
	}
	if err := decodeList(stored.Tags, &job.Tags); err != nil {
		return nil, fmt.Errorf("decode job tags: %w", err)
	}
	if err := decodeList(stored.AttemptedBy, &job.AttemptedBy); err != nil {
		return nil, fmt.Errorf("decode job attempted_by: %w", err)
	}
	return &job, nil
}

func decodeList(raw json.RawMessage, target any) error {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", "{}":
		return nil
	}
	return json.Unmarshal(raw, target)
}

func decodeJobs(values []string) ([]*tasker.JobRow, error) {
	jobs := make([]*tasker.JobRow, 0, len(values))
	for _, value := range values {
		job, err := decodeJob(value)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

func matchesFilter(job *tasker.JobRow, filter tasker.JobFilter) bool {
	if len(filter.States) > 0 && !contains(filter.States, job.State) {
		return false
	}
	if len(filter.Queues) > 0 && !contains(filter.Queues, job.Queue) {
		return false
	}
	if len(filter.Kinds) > 0 && !contains(filter.Kinds, job.Kind) {
		return false
	}
	for _, tag := range filter.Tags {
		if !contains(job.Tags, tag) {
			return false
		}
	}
	search := strings.ToLower(filter.Search)
	return search == "" || strings.Contains(strings.ToLower(job.Kind), search) || strings.Contains(strings.ToLower(job.UUID), search)
}

func sortJobs(jobs []*tasker.JobRow, orderBy, order string) {
	allowed := map[string]func(*tasker.JobRow, *tasker.JobRow) int{
		"id":           func(a, b *tasker.JobRow) int { return compare(a.ID, b.ID) },
		"uuid":         func(a, b *tasker.JobRow) int { return strings.Compare(a.UUID, b.UUID) },
		"queue":        func(a, b *tasker.JobRow) int { return strings.Compare(string(a.Queue), string(b.Queue)) },
		"kind":         func(a, b *tasker.JobRow) int { return strings.Compare(a.Kind, b.Kind) },
		"state":        func(a, b *tasker.JobRow) int { return strings.Compare(string(a.State), string(b.State)) },
		"priority":     func(a, b *tasker.JobRow) int { return compare(a.Priority, b.Priority) },
		"attempt":      func(a, b *tasker.JobRow) int { return compare(a.Attempt, b.Attempt) },
		"scheduled_at": func(a, b *tasker.JobRow) int { return a.ScheduledAt.Compare(b.ScheduledAt) },
		"created_at":   func(a, b *tasker.JobRow) int { return a.CreatedAt.Compare(b.CreatedAt) },
	}
	cmp, ok := allowed[orderBy]
	if !ok {
		cmp = allowed["created_at"]
	}
	desc := strings.ToLower(order) != "asc"
	sort.SliceStable(jobs, func(i, j int) bool {
		result := cmp(jobs[i], jobs[j])
		if result == 0 {
			result = compare(jobs[i].ID, jobs[j].ID)
		}
		if desc {
			return result > 0
		}
		return result < 0
	})
}

func transitionError(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "TASKER_JOB_NOT_FOUND") {
		return tasker.ErrJobNotFound
	}
	if strings.Contains(err.Error(), "TASKER_INVALID_TRANSITION") {
		return tasker.ErrInvalidTransition
	}
	return err
}

func contains[T comparable](values []T, value T) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func compare[T ~int | ~uint64](a, b T) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func redisInt(value interface{}) (int64, error) {
	switch value := value.(type) {
	case int64:
		return value, nil
	case string:
		var result int64
		_, err := fmt.Sscan(value, &result)
		return result, err
	default:
		return 0, fmt.Errorf("redis driver: unexpected integer %T", value)
	}
}

func unixMicros(value time.Time) int64  { return value.UnixNano() / int64(time.Microsecond) }
func formatTime(value time.Time) string { return value.Format(time.RFC3339Nano) }

func ttlMillis(ttl time.Duration) int64 {
	value := ttl.Milliseconds()
	if value < 1 {
		return 1
	}
	return value
}

var _ tasker.LeaseDriver = (*Driver)(nil)

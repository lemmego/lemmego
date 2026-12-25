// A React hook over the client.
//
// Every browser global it touches is read inside useEffect, which is the
// guarantee that matters: effects do not run under renderToString, so this is
// inert in a server renderer. Reading window during a render is the bug that
// has already cost this project a day — on a page that read
// window.location.search in a component body and answered 500 from the
// renderer.

import { useEffect, useRef, useState } from "react";
import {
  broadcastDefaults,
  connect,
  type BroadcastEvent,
  type ConnectOptions,
  type Connection,
  type ConnectionState,
  type Handlers,
  type Member,
  type PresenceHandlers,
} from "./broadcast";

/**
 * Subscribe to a channel for as long as the component is mounted.
 *
 * The handlers are kept in a ref and read through it, so a parent that
 * re-renders on every keystroke does not tear the subscription down and
 * build it again — which would reconnect the stream and ask the application
 * to re-fetch, repeatedly.
 */
export function useBroadcast(
  channel: string | null | undefined,
  handlers: Handlers,
  options: ConnectOptions = {},
): void {
  const latest = useRef(handlers);
  latest.current = handlers;

  const resync = useRef(options.onResync);
  resync.current = options.onResync;

  useEffect(() => {
    if (!channel) return;

    const connection = sharedConnection({
      ...options,
      onResync: () => resync.current?.(),
    });

    const unsubscribe = connection.subscribe(channel, {
      // One indirection so the identity of this object is stable across
      // renders while the functions behind it stay current.
      ...proxyHandlers(latest),
    });

    return unsubscribe;
    // Only the channel and the mount matter. The handlers are read through a
    // ref on purpose, so they are deliberately not dependencies.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [channel, options.prefix, options.transport]);
}

/**
 * Join a presence channel ("presence-…") for as long as the component is
 * mounted, and return who is on it — everybody, you included — kept current
 * as people come and go. `handlers` hear the changes as they happen, and
 * `events` the channel's ordinary events, if it has any.
 *
 *   const members = usePresence(`presence-room.${id}`, {
 *     joining: (m) => toast(`${(m.info as { name: string }).name} is here`),
 *   });
 *
 * Read through refs like useBroadcast's handlers, so a parent re-rendering
 * does not rejoin.
 */
export function usePresence(
  channel: string | null | undefined,
  handlers: PresenceHandlers = {},
  events: Handlers = {},
  options: ConnectOptions = {},
): Member[] {
  const [members, setMembers] = useState<Member[]>([]);
  const latest = useRef(handlers);
  latest.current = handlers;
  const latestEvents = useRef(events);
  latestEvents.current = events;

  useEffect(() => {
    if (!channel) return;
    const connection = sharedConnection(options);
    const unsubscribe = connection.subscribe(channel, proxyHandlers(latestEvents), {
      here: (list) => {
        setMembers(list);
        latest.current.here?.(list);
      },
      joining: (member) => {
        setMembers(connection.members(channel));
        latest.current.joining?.(member);
      },
      leaving: (member) => {
        setMembers(connection.members(channel));
        latest.current.leaving?.(member);
      },
    });
    return () => {
      unsubscribe();
      setMembers([]);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [channel, options.prefix, options.transport]);

  return members;
}

/**
 * The state of the tab's shared connection — "connecting", "open" or
 * "closed" — for a component that shows whether it is live, as Echo's
 * `subscribed` callback was used for.
 *
 * It reports the connection, not one channel: the server acknowledges a
 * channel added mid-connection only by refusing it, and a refusal is logged by
 * the client. Unlike ConnectOptions.onStateChange, which only the component
 * that opened the connection hears, every component using this hears it.
 */
export function useBroadcastState(options: ConnectOptions = {}): ConnectionState {
  const [state, setState] = useState<ConnectionState>("closed");
  useEffect(
    () => listenToState(options, setState),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [options.prefix, options.transport],
  );
  return state;
}

// proxyHandlers builds a handler map that forwards to whatever is current.
//
// The keys have to be known at subscribe time, so the map is built from the
// handlers present on the first render. A component that adds an event name
// later needs a different channel or a remount — which is a fair trade for
// not reconnecting on every parent render.
function proxyHandlers(latest: { current: Handlers }): Handlers {
  const forwarding: Handlers = {};
  for (const name of Object.keys(latest.current)) {
    forwarding[name] = (event: BroadcastEvent) => latest.current[name]?.(event);
  }
  return forwarding;
}

// One connection per transport and prefix, shared by every hook.
//
// A connection per component would open one HTTP connection per component,
// and a browser caps an origin at about six over HTTP/1.1 — so three
// components with a stream each would starve the page's own requests.
//
// Kept per key rather than replaced, because replacing closed a connection
// that other mounted components were still subscribed through, and nothing
// told them. Choose the transport once with configureBroadcast and there is
// one key, and one connection.
const shared = new Map<string, Connection>();

// Who wants to hear a shared connection's state, per key. The connection takes
// one onStateChange — the first caller's — so useBroadcastState listens here
// instead, beside it.
const stateListeners = new Map<string, Set<(state: ConnectionState) => void>>();

function connectionKey(options: ConnectOptions): { key: string; prefix: string; transport: "sse" | "ws" } {
  const fallback = broadcastDefaults();
  const prefix = options.prefix ?? fallback.prefix;
  const transport = options.transport ?? fallback.transport;
  return { key: `${prefix}:${transport}`, prefix, transport };
}

function sharedConnection(options: ConnectOptions): Connection {
  const { key, prefix, transport } = connectionKey(options);
  let connection = shared.get(key);
  if (!connection) {
    connection = connect({
      ...options,
      prefix,
      transport,
      onStateChange: (state) => {
        options.onStateChange?.(state);
        for (const listener of stateListeners.get(key) ?? []) listener(state);
      },
    });
    shared.set(key, connection);
  }
  return connection;
}

// listenToState registers a state listener for the connection options name,
// calls it with the state now, and returns the way to stop.
function listenToState(options: ConnectOptions, listener: (state: ConnectionState) => void): () => void {
  const { key } = connectionKey(options);
  let listeners = stateListeners.get(key);
  if (!listeners) {
    listeners = new Set();
    stateListeners.set(key, listeners);
  }
  listeners.add(listener);
  listener(shared.get(key)?.state() ?? "closed");
  return () => listeners?.delete(listener);
}

package plugin

// Source archive limits shared by the Lemmego CLI and marketplace.
const (
	MaxSourceArchiveBytes  int64  = 64 << 20
	MaxSourceExpandedBytes uint64 = 256 << 20
	MaxSourceArchiveFiles         = 5000
	MaxSourceMetadataBytes int64  = 1 << 20
)

package crewpack

// Default limits from docs/CONTRACT.md section 3.2.
const (
	DefaultMaxEntries    = 200000
	DefaultMaxFileBytes  = int64(64) << 30  // 64 GiB per extracted file
	DefaultMaxTotalBytes = int64(256) << 30 // 256 GiB total extracted
	DefaultMaxPathLength = 240
	DefaultMaxDepth      = 32
)

// Zip-bomb heuristics from docs/CONTRACT.md section 3.2.
const (
	// MaxFileCompressionRatio: a single entry whose uncompressed/compressed
	// ratio exceeds this AND whose uncompressed size exceeds
	// CompressionRatioMinSize is rejected.
	MaxFileCompressionRatio = 1000.0
	// CompressionRatioMinSize is the minimum uncompressed size for the
	// per-file ratio rule to apply (10 MiB).
	CompressionRatioMinSize = int64(10) << 20
	// MaxTotalCompressionRatio: whole-archive uncompressed/compressed ratio.
	MaxTotalCompressionRatio = 200.0
)

// Limits bounds archive verification/extraction. Zero (or negative) fields are
// replaced by their defaults, so Limits{} means DefaultLimits().
type Limits struct {
	MaxEntries    int
	MaxFileBytes  int64
	MaxTotalBytes int64
	MaxPathLength int
	MaxDepth      int
}

// DefaultLimits returns the contract defaults.
func DefaultLimits() Limits {
	return Limits{
		MaxEntries:    DefaultMaxEntries,
		MaxFileBytes:  DefaultMaxFileBytes,
		MaxTotalBytes: DefaultMaxTotalBytes,
		MaxPathLength: DefaultMaxPathLength,
		MaxDepth:      DefaultMaxDepth,
	}
}

// WithDefaults returns l with every non-positive field replaced by its default.
func (l Limits) WithDefaults() Limits {
	d := DefaultLimits()
	if l.MaxEntries <= 0 {
		l.MaxEntries = d.MaxEntries
	}
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = d.MaxFileBytes
	}
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = d.MaxTotalBytes
	}
	if l.MaxPathLength <= 0 {
		l.MaxPathLength = d.MaxPathLength
	}
	if l.MaxDepth <= 0 {
		l.MaxDepth = d.MaxDepth
	}
	return l
}

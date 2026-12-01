package capture

import "errors"

// Errors reported by the record file reader, the player and the sinks. Callers
// classify with errors.Is; the message carries the path and the offset.
var (
	// ErrClosed is returned by a sink that was written to after Close.
	ErrClosed = errors.New("capture: sink closed")
	// ErrNotRecord reports a file whose magic does not match the format.
	ErrNotRecord = errors.New("capture: not a record file")
	// ErrVersion reports a record file written by an incompatible version.
	ErrVersion = errors.New("capture: unsupported record version")
	// ErrCorrupt reports a record whose length or checksum is invalid.
	ErrCorrupt = errors.New("capture: corrupt record")
	// ErrTruncated reports a record cut short by the end of the file.
	ErrTruncated = errors.New("capture: truncated record")
	// ErrOutOfOrder reports a replay where sequence numbers do not increase,
	// which means records from different recordings were mixed.
	ErrOutOfOrder = errors.New("capture: records out of sequence")
	// ErrMetadata reports metadata that cannot be written or files in one
	// directory that disagree about the protocol they contain.
	ErrMetadata = errors.New("capture: metadata")
	// ErrNoRecords reports a replay path with nothing to read.
	ErrNoRecords = errors.New("capture: no record files")
)

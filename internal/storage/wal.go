package storage

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	// OpPut inserts or updates a key/value entry in the WAL.
	OpPut byte = 1
	// OpDelete marks a key as deleted (tombstone) in the WAL.
	OpDelete byte = 2

	frameHeaderSize = 8 // 4 bytes payloadLen + 4 bytes CRC32-IEEE
	minPayloadSize  = 5 // 1 byte Op + 4 bytes keyLen
	maxPayloadSize  = 16 << 20 // 16 MiB safety cap against corrupt length headers
)

var (
	// ErrTruncatedFrame indicates a partial/torn record at the tail of the WAL.
	ErrTruncatedFrame = errors.New("storage: truncated WAL frame")
	// ErrCorruptFrame indicates a checksum mismatch or malformed WAL record.
	ErrCorruptFrame = errors.New("storage: corrupt WAL frame")
	// ErrInvalidOp indicates an unrecognized WAL operation byte.
	ErrInvalidOp = errors.New("storage: invalid WAL operation")
	// ErrWALClosed indicates an operation was attempted on a closed WAL.
	ErrWALClosed = errors.New("storage: WAL is closed")
)

// Record represents a single logical entry persisted in the WAL.
type Record struct {
	Op    byte
	Key   []byte
	Value []byte
}

// RecoveryStats summarizes what happened when opening and replaying a WAL file.
type RecoveryStats struct {
	RecordsRecovered int
	ValidOffset      int64
	TruncatedBytes   int64
	HadTornTail      bool
	HadCorruptTail   bool
}

// WALOptions configures WAL open and crash-recovery behavior.
type WALOptions struct {
	// TruncateCorruptTail allows recovery to truncate trailing frames that fail
	// CRC validation (useful when an unclean power loss leaves garbage bytes at
	// the tail). When false (default), CRC mismatches return ErrCorruptFrame.
	TruncateCorruptTail bool
}

// Encode serializes a Record into the binary WAL frame format:
//
//	[4B little-endian payloadLen][4B little-endian CRC32-IEEE(payload)][payload]
//	payload = [1B Op][4B little-endian keyLen][key bytes][value bytes]
func Encode(rec Record) ([]byte, error) {
	if rec.Op != OpPut && rec.Op != OpDelete {
		return nil, fmt.Errorf("%w: %d", ErrInvalidOp, rec.Op)
	}
	payloadLen := minPayloadSize + len(rec.Key) + len(rec.Value)
	if payloadLen > maxPayloadSize {
		return nil, fmt.Errorf("storage: record payload %d exceeds max %d", payloadLen, maxPayloadSize)
	}

	frame := make([]byte, frameHeaderSize+payloadLen)
	binary.LittleEndian.PutUint32(frame[0:4], uint32(payloadLen))

	payload := frame[frameHeaderSize:]
	payload[0] = rec.Op
	binary.LittleEndian.PutUint32(payload[1:5], uint32(len(rec.Key)))
	copy(payload[5:5+len(rec.Key)], rec.Key)
	copy(payload[5+len(rec.Key):], rec.Value)

	checksum := crc32.ChecksumIEEE(payload)
	binary.LittleEndian.PutUint32(frame[4:8], checksum)
	return frame, nil
}

// DecodeNext reads and validates the next WAL frame from r.
// It returns io.EOF only when 0 bytes remain at a clean frame boundary.
func DecodeNext(r io.Reader) (Record, int, error) {
	var header [frameHeaderSize]byte
	n, err := io.ReadFull(r, header[:])
	if err != nil {
		if errors.Is(err, io.EOF) && n == 0 {
			return Record{}, 0, io.EOF
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return Record{}, n, ErrTruncatedFrame
		}
		return Record{}, n, err
	}

	payloadLen := binary.LittleEndian.Uint32(header[0:4])
	expectedCRC := binary.LittleEndian.Uint32(header[4:8])

	if payloadLen < minPayloadSize || payloadLen > maxPayloadSize {
		return Record{}, frameHeaderSize, fmt.Errorf("%w: invalid payload length %d", ErrCorruptFrame, payloadLen)
	}

	payload := make([]byte, payloadLen)
	pn, err := io.ReadFull(r, payload)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return Record{}, frameHeaderSize + pn, ErrTruncatedFrame
		}
		return Record{}, frameHeaderSize + pn, err
	}

	actualCRC := crc32.ChecksumIEEE(payload)
	if actualCRC != expectedCRC {
		return Record{}, frameHeaderSize + int(payloadLen), fmt.Errorf(
			"%w: crc mismatch (expected 0x%08x, got 0x%08x)",
			ErrCorruptFrame, expectedCRC, actualCRC,
		)
	}

	op := payload[0]
	if op != OpPut && op != OpDelete {
		return Record{}, frameHeaderSize + int(payloadLen), fmt.Errorf("%w: unknown op %d", ErrCorruptFrame, op)
	}

	keyLen := binary.LittleEndian.Uint32(payload[1:5])
	if uint64(minPayloadSize)+uint64(keyLen) > uint64(payloadLen) {
		return Record{}, frameHeaderSize + int(payloadLen), fmt.Errorf(
			"%w: key length %d exceeds payload %d",
			ErrCorruptFrame, keyLen, payloadLen,
		)
	}

	key := make([]byte, keyLen)
	copy(key, payload[5:5+keyLen])

	valLen := int(payloadLen) - minPayloadSize - int(keyLen)
	val := make([]byte, valLen)
	copy(val, payload[5+keyLen:])

	return Record{
		Op:    op,
		Key:   key,
		Value: val,
	}, frameHeaderSize + int(payloadLen), nil
}

// WAL is an append-only, fsync-backed write-ahead log.
type WAL struct {
	mu     sync.Mutex
	path   string
	file   *os.File
	offset int64
	closed bool
}

// OpenWAL opens (or creates) a WAL at path, replays all valid records, and
// truncates any partial torn frame at the tail. CRC mismatches return ErrCorruptFrame.
func OpenWAL(path string) (*WAL, []Record, RecoveryStats, error) {
	return OpenWALWithOptions(path, WALOptions{})
}

// OpenWALWithOptions opens a WAL with explicit recovery options.
func OpenWALWithOptions(path string, opts WALOptions) (*WAL, []Record, RecoveryStats, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, nil, RecoveryStats{}, fmt.Errorf("storage: create WAL directory: %w", err)
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, RecoveryStats{}, fmt.Errorf("storage: open WAL: %w", err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, RecoveryStats{}, fmt.Errorf("storage: stat WAL: %w", err)
	}
	fileSize := info.Size()

	records := make([]Record, 0)
	var validOffset int64
	var stats RecoveryStats

	reader := bufio.NewReader(f)
	for {
		rec, bytesRead, err := DecodeNext(reader)
		if err == nil {
			records = append(records, rec)
			validOffset += int64(bytesRead)
			continue
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, ErrTruncatedFrame) {
			stats.HadTornTail = true
			break
		}
		if errors.Is(err, ErrCorruptFrame) && opts.TruncateCorruptTail {
			stats.HadCorruptTail = true
			break
		}
		_ = f.Close()
		return nil, nil, RecoveryStats{}, fmt.Errorf("storage: recover WAL at offset %d: %w", validOffset, err)
	}

	if validOffset < fileSize {
		if err := f.Truncate(validOffset); err != nil {
			_ = f.Close()
			return nil, nil, RecoveryStats{}, fmt.Errorf("storage: truncate WAL tail to %d: %w", validOffset, err)
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return nil, nil, RecoveryStats{}, fmt.Errorf("storage: sync truncated WAL: %w", err)
		}
		stats.TruncatedBytes = fileSize - validOffset
	}

	if _, err := f.Seek(validOffset, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, nil, RecoveryStats{}, fmt.Errorf("storage: seek WAL to %d: %w", validOffset, err)
	}

	stats.RecordsRecovered = len(records)
	stats.ValidOffset = validOffset

	return &WAL{
		path:   path,
		file:   f,
		offset: validOffset,
	}, records, stats, nil
}

// Append writes a single record to the WAL and calls Sync for durability.
func (w *WAL) Append(rec Record) error {
	return w.AppendBatch([]Record{rec})
}

// AppendBatch encodes all records, writes them sequentially, and calls Sync once.
func (w *WAL) AppendBatch(recs []Record) error {
	if len(recs) == 0 {
		return nil
	}

	encoded := make([][]byte, len(recs))
	totalLen := 0
	for i, rec := range recs {
		frame, err := Encode(rec)
		if err != nil {
			return err
		}
		encoded[i] = frame
		totalLen += len(frame)
	}

	buf := make([]byte, 0, totalLen)
	for _, frame := range encoded {
		buf = append(buf, frame...)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return ErrWALClosed
	}

	if err := writeAll(w.file, buf); err != nil {
		// Attempt to roll back any partial write in this batch so the file offset stays clean.
		_ = w.file.Truncate(w.offset)
		_, _ = w.file.Seek(w.offset, io.SeekStart)
		return fmt.Errorf("storage: write WAL batch: %w", err)
	}

	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("storage: sync WAL batch: %w", err)
	}

	w.offset += int64(len(buf))
	return nil
}

// Path returns the filesystem path of the WAL file.
func (w *WAL) Path() string {
	return w.path
}

// Size returns the current committed byte offset of the WAL.
func (w *WAL) Size() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.offset
}

// Close syncs and closes the underlying WAL file.
func (w *WAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true

	syncErr := w.file.Sync()
	closeErr := w.file.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func writeAll(f *os.File, data []byte) error {
	for len(data) > 0 {
		n, err := f.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

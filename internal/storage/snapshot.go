package storage

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	walFileName      = "ledger.wal"
	snapshotFileName = "ledger.snapshot"
)

// Store combines an atomic snapshot file with an append-only WAL so startup
// recovers the snapshot first and replays any newer WAL frames on top.
type Store struct {
	dir          string
	walPath      string
	snapshotPath string
	wal          *WAL
}

// StoreRecoveryStats reports what was loaded during OpenStore.
type StoreRecoveryStats struct {
	SnapshotRecords int
	WALStats        RecoveryStats
}

// OpenStore opens a storage directory, reads any existing snapshot, replays
// the WAL on top, and returns the combined record stream in chronological order.
func OpenStore(dir string) (*Store, []Record, StoreRecoveryStats, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, StoreRecoveryStats{}, fmt.Errorf("storage: create data dir: %w", err)
	}

	snapPath := filepath.Join(dir, snapshotFileName)
	walPath := filepath.Join(dir, walFileName)

	snapRecords, err := ReadSnapshot(snapPath)
	if err != nil {
		return nil, nil, StoreRecoveryStats{}, err
	}

	w, walRecords, walStats, err := OpenWAL(walPath)
	if err != nil {
		return nil, nil, StoreRecoveryStats{}, err
	}

	all := make([]Record, 0, len(snapRecords)+len(walRecords))
	all = append(all, snapRecords...)
	all = append(all, walRecords...)

	return &Store{
			dir:          dir,
			walPath:      walPath,
			snapshotPath: snapPath,
			wal:          w,
		}, all, StoreRecoveryStats{
			SnapshotRecords: len(snapRecords),
			WALStats:        walStats,
		}, nil
}

// Append persists a single record durably to the WAL.
func (s *Store) Append(rec Record) error {
	return s.wal.Append(rec)
}

// AppendBatch persists a batch of records durably to the WAL.
func (s *Store) AppendBatch(recs []Record) error {
	return s.wal.AppendBatch(recs)
}

// Compact atomically writes all live records into the snapshot file (via temp
// file + Sync + Rename) and then resets the WAL to an empty file.
func (s *Store) Compact(liveRecords []Record) error {
	if err := WriteSnapshot(s.snapshotPath, liveRecords); err != nil {
		return err
	}

	if err := s.wal.Close(); err != nil {
		return fmt.Errorf("storage: close WAL before reset: %w", err)
	}

	tmpWAL := s.walPath + ".tmp"
	f, err := os.OpenFile(tmpWAL, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("storage: create temp WAL: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("storage: sync temp WAL: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("storage: close temp WAL: %w", err)
	}
	if err := os.Rename(tmpWAL, s.walPath); err != nil {
		return fmt.Errorf("storage: replace WAL after compact: %w", err)
	}

	w, _, _, err := OpenWAL(s.walPath)
	if err != nil {
		return fmt.Errorf("storage: reopen compacted WAL: %w", err)
	}
	s.wal = w
	return nil
}

// WALSize returns the current WAL byte size.
func (s *Store) WALSize() int64 {
	return s.wal.Size()
}

// Close closes the underlying WAL.
func (s *Store) Close() error {
	return s.wal.Close()
}

// WriteSnapshot writes records using CRC32 WAL frames to a temp file, calls
// Sync, closes it, and atomically swaps it into path via os.Rename.
func WriteSnapshot(path string, records []Record) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("storage: create snapshot dir: %w", err)
	}

	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("storage: create temp snapshot: %w", err)
	}

	bw := bufio.NewWriter(f)
	for _, rec := range records {
		frame, err := Encode(rec)
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if _, err := bw.Write(frame); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return fmt.Errorf("storage: write snapshot frame: %w", err)
		}
	}

	if err := bw.Flush(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("storage: flush snapshot: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("storage: sync snapshot: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("storage: close snapshot: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("storage: atomic rename snapshot: %w", err)
	}
	return nil
}

// ReadSnapshot reads and CRC-verifies all records in a snapshot file.
// If the snapshot file does not exist, it returns an empty slice and nil error.
func ReadSnapshot(path string) ([]Record, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("storage: open snapshot: %w", err)
	}
	defer f.Close()

	reader := bufio.NewReader(f)
	records := make([]Record, 0)
	for {
		rec, _, err := DecodeNext(reader)
		if err == nil {
			records = append(records, rec)
			continue
		}
		if errors.Is(err, io.EOF) {
			return records, nil
		}
		return nil, fmt.Errorf("storage: corrupt snapshot: %w", err)
	}
}

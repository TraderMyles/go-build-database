package storage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	rec := Record{
		Op:    OpPut,
		Key:   []byte("tx-001"),
		Value: []byte(`{"amount_minor":12050,"currency":"GBP"}`),
	}

	frame, err := Encode(rec)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	payloadLen := binary.LittleEndian.Uint32(frame[0:4])
	expectedPayloadLen := uint32(minPayloadSize + len(rec.Key) + len(rec.Value))
	if payloadLen != expectedPayloadLen {
		t.Fatalf("expected payloadLen=%d, got %d", expectedPayloadLen, payloadLen)
	}
	if len(frame) != frameHeaderSize+int(payloadLen) {
		t.Fatalf("expected frame len=%d, got %d", frameHeaderSize+int(payloadLen), len(frame))
	}

	got, n, err := DecodeNext(bytes.NewReader(frame))
	if err != nil {
		t.Fatalf("DecodeNext failed: %v", err)
	}
	if n != len(frame) {
		t.Fatalf("expected bytesRead=%d, got %d", len(frame), n)
	}
	if got.Op != rec.Op || !bytes.Equal(got.Key, rec.Key) || !bytes.Equal(got.Value, rec.Value) {
		t.Fatalf("decoded record mismatch: got %+v, want %+v", got, rec)
	}
}

func TestWAL_AppendReopenReplay(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "ledger.wal")

	w, recs, stats, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL initial failed: %v", err)
	}
	if len(recs) != 0 || stats.RecordsRecovered != 0 {
		t.Fatalf("expected empty initial WAL, got %d records", len(recs))
	}

	want := []Record{
		{Op: OpPut, Key: []byte("tx-001"), Value: []byte("15000")},
		{Op: OpPut, Key: []byte("tx-002"), Value: []byte("-4200")},
		{Op: OpPut, Key: []byte("tx-003"), Value: []byte("9900")},
	}

	if err := w.Append(want[0]); err != nil {
		t.Fatalf("Append 0 failed: %v", err)
	}
	if err := w.AppendBatch(want[1:]); err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	w2, got, stats2, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL reopen failed: %v", err)
	}
	defer w2.Close()

	if stats2.RecordsRecovered != len(want) || stats2.TruncatedBytes != 0 || stats2.HadTornTail {
		t.Fatalf("unexpected recovery stats: %+v", stats2)
	}
	assertRecordsEqual(t, got, want)
}

func TestWAL_CrashRecoveryTornTail(t *testing.T) {
	cases := []struct {
		name      string
		tearBytes func(fullFrame []byte) []byte
	}{
		{
			name: "torn_header",
			tearBytes: func(fullFrame []byte) []byte {
				return fullFrame[:3] // incomplete 8-byte header
			},
		},
		{
			name: "torn_payload",
			tearBytes: func(fullFrame []byte) []byte {
				return fullFrame[:len(fullFrame)-4] // full header, truncated payload
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			walPath := filepath.Join(t.TempDir(), "ledger.wal")

			w, _, _, err := OpenWAL(walPath)
			if err != nil {
				t.Fatalf("OpenWAL failed: %v", err)
			}

			committed := []Record{
				{Op: OpPut, Key: []byte("tx-001"), Value: []byte("125000")},
				{Op: OpPut, Key: []byte("tx-002"), Value: []byte("-32000")},
			}
			if err := w.AppendBatch(committed); err != nil {
				t.Fatalf("AppendBatch failed: %v", err)
			}
			committedSize := w.Size()
			if err := w.Close(); err != nil {
				t.Fatalf("Close failed: %v", err)
			}

			// Simulate a crash mid-write by appending a partial frame directly to disk.
			uncommittedFrame, err := Encode(Record{
				Op:    OpPut,
				Key:   []byte("tx-003-crashed"),
				Value: []byte("-99999"),
			})
			if err != nil {
				t.Fatalf("Encode uncommitted failed: %v", err)
			}
			torn := tc.tearBytes(uncommittedFrame)
			f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				t.Fatalf("open for torn append failed: %v", err)
			}
			if _, err := f.Write(torn); err != nil {
				_ = f.Close()
				t.Fatalf("write torn tail failed: %v", err)
			}
			_ = f.Close()

			// Reopen WAL: committed records must survive and torn tail must be truncated.
			w2, recovered, stats, err := OpenWAL(walPath)
			if err != nil {
				t.Fatalf("OpenWAL after torn tail failed: %v", err)
			}
			if !stats.HadTornTail {
				t.Fatalf("expected HadTornTail=true, got %+v", stats)
			}
			if stats.TruncatedBytes != int64(len(torn)) {
				t.Fatalf("expected TruncatedBytes=%d, got %d", len(torn), stats.TruncatedBytes)
			}
			if stats.ValidOffset != committedSize {
				t.Fatalf("expected ValidOffset=%d, got %d", committedSize, stats.ValidOffset)
			}
			assertRecordsEqual(t, recovered, committed)

			// Verify subsequent appends after recovery work cleanly and replay properly.
			afterRecovery := Record{Op: OpPut, Key: []byte("tx-004"), Value: []byte("45000")}
			if err := w2.Append(afterRecovery); err != nil {
				t.Fatalf("Append after recovery failed: %v", err)
			}
			if err := w2.Close(); err != nil {
				t.Fatalf("Close w2 failed: %v", err)
			}

			w3, finalRecs, finalStats, err := OpenWAL(walPath)
			if err != nil {
				t.Fatalf("OpenWAL final failed: %v", err)
			}
			defer w3.Close()

			if finalStats.TruncatedBytes != 0 || finalStats.HadTornTail {
				t.Fatalf("expected clean final recovery, got %+v", finalStats)
			}
			assertRecordsEqual(t, finalRecs, append(committed, afterRecovery))
		})
	}
}

func TestWAL_CorruptCRCDetectionAndRepairOption(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "corrupt.wal")

	w, _, _, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL failed: %v", err)
	}
	committed := []Record{
		{Op: OpPut, Key: []byte("tx-001"), Value: []byte("10000")},
		{Op: OpPut, Key: []byte("tx-002"), Value: []byte("-2500")},
	}
	if err := w.AppendBatch(committed); err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Flip a bit inside the last byte of the second frame.
	raw, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	raw[len(raw)-1] ^= 0xFF
	if err := os.WriteFile(walPath, raw, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// Strict default OpenWAL must report ErrCorruptFrame rather than silently dropping data.
	_, _, _, err = OpenWAL(walPath)
	if !errors.Is(err, ErrCorruptFrame) {
		t.Fatalf("expected ErrCorruptFrame, got %v", err)
	}

	// With TruncateCorruptTail enabled, the valid prefix recovers cleanly.
	wRepaired, recs, stats, err := OpenWALWithOptions(walPath, WALOptions{TruncateCorruptTail: true})
	if err != nil {
		t.Fatalf("OpenWALWithOptions repair failed: %v", err)
	}
	defer wRepaired.Close()

	if !stats.HadCorruptTail || stats.TruncatedBytes == 0 {
		t.Fatalf("expected HadCorruptTail and TruncatedBytes > 0, got %+v", stats)
	}
	assertRecordsEqual(t, recs, committed[:1])
}

func TestWAL_SubprocessCrashRecovery(t *testing.T) {
	if crashPath := os.Getenv("WAL_CRASH_HELPER_PATH"); crashPath != "" {
		w, _, _, err := OpenWAL(crashPath)
		if err != nil {
			os.Exit(2)
		}
		if err := w.AppendBatch([]Record{
			{Op: OpPut, Key: []byte("tx-crash-1"), Value: []byte("50000")},
			{Op: OpPut, Key: []byte("tx-crash-2"), Value: []byte("-12500")},
		}); err != nil {
			os.Exit(3)
		}
		// Write partial bytes to simulate mid-write power/process death without Close().
		partial, _ := Encode(Record{Op: OpPut, Key: []byte("tx-crash-3"), Value: []byte("99999")})
		_, _ = w.file.Write(partial[:len(partial)/2])
		os.Exit(1) // abrupt exit without closing FD
	}

	walPath := filepath.Join(t.TempDir(), "subprocess.wal")
	cmd := exec.Command(os.Args[0], "-test.run=^TestWAL_SubprocessCrashRecovery$")
	cmd.Env = append(os.Environ(), "WAL_CRASH_HELPER_PATH="+walPath)
	err := cmd.Run()
	if err == nil {
		t.Fatalf("expected helper subprocess to exit with non-zero crash code")
	}

	w, recs, stats, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL after subprocess crash failed: %v", err)
	}
	defer w.Close()

	if !stats.HadTornTail || stats.TruncatedBytes == 0 {
		t.Fatalf("expected torn tail truncation after crash, got %+v", stats)
	}
	want := []Record{
		{Op: OpPut, Key: []byte("tx-crash-1"), Value: []byte("50000")},
		{Op: OpPut, Key: []byte("tx-crash-2"), Value: []byte("-12500")},
	}
	assertRecordsEqual(t, recs, want)
}

func assertRecordsEqual(t *testing.T, got, want []Record) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("record count mismatch: got %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Op != want[i].Op ||
			!bytes.Equal(got[i].Key, want[i].Key) ||
			!bytes.Equal(got[i].Value, want[i].Value) {
			t.Fatalf("record[%d] mismatch:\n got: %+v\nwant: %+v", i, got[i], want[i])
		}
	}
}

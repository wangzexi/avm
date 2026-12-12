package diskgrow

import (
	"bytes"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

const fixtureSectors = 8192

func fixture(t *testing.T, mutate func([]byte)) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := f.Truncate(fixtureSectors * sector); err != nil {
		t.Fatal(err)
	}
	mbr, header, table := make([]byte, sector), make([]byte, sector), make([]byte, tableBytes)
	mbr[450], mbr[510], mbr[511] = 0xee, 0x55, 0xaa
	le.PutUint32(mbr[454:], 1)
	le.PutUint32(mbr[458:], fixtureSectors-1)
	copy(header, "EFI PART")
	le.PutUint32(header[8:], 0x10000)
	le.PutUint32(header[12:], 92)
	le.PutUint64(header[40:], 34)
	header[56] = 7
	le.PutUint32(header[80:], 128)
	le.PutUint32(header[84:], 128)
	for i, part := range []struct {
		kind        [16]byte
		first, last uint64
	}{{iscType, 40, 1023}, {apfsType, 1024, 4095}, {recoveryType, 4096, 6144}} {
		e := table[i*entrySize:]
		copy(e, part.kind[:])
		e[16] = byte(i + 1)
		le.PutUint64(e[32:], part.first)
		le.PutUint64(e[40:], part.last)
	}
	if mutate != nil {
		mutate(table)
	}
	g := layout{header: header, table: table}
	last := uint64(fixtureSectors - 1)
	writeFixture(t, f, 0, mbr)
	writeFixture(t, f, 1, g.makeHeader(1, last, 2, last-33))
	writeFixture(t, f, 2, table)
	writeFixture(t, f, last-32, table)
	writeFixture(t, f, last, g.makeHeader(last, 1, last-32, last-33))
	writeFixture(t, f, 6144, []byte("recovery-data"))
	return f
}

func writeFixture(t *testing.T, f *os.File, lba uint64, data []byte) {
	t.Helper()
	if _, err := f.WriteAt(data, int64(lba)*sector); err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, f *os.File, lba uint64, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	if _, err := f.ReadAt(data, int64(lba)*sector); err != nil {
		t.Fatal(err)
	}
	return data
}

type recordedImage struct {
	*os.File
	writes [][2]int64
}

func (f *recordedImage) WriteAt(data []byte, offset int64) (int, error) {
	f.writes = append(f.writes, [2]int64{offset, offset + int64(len(data))})
	return f.File.WriteAt(data, offset)
}

func TestMoveRecovery(t *testing.T) {
	f := fixture(t, nil)
	const newSectors = 16384
	g, err := readLayout(f, fixtureSectors*sector, newSectors*sector)
	if err != nil {
		t.Fatal(err)
	}
	original := readFixture(t, f, 4096, 2049*sector)
	oldTable := bytes.Clone(g.table)
	recorded := &recordedImage{File: f}
	if err := g.grow(recorded); err != nil {
		t.Fatal(err)
	}
	const destination = 12288
	if actual := readFixture(t, f, destination, len(original)); !bytes.Equal(actual, original) {
		t.Fatal("Recovery contents differ")
	}
	for _, span := range recorded.writes {
		if span[0] < (destination+alignment)*sector && span[1] > destination*sector {
			t.Errorf("write to sparse Recovery range: %v", span)
		}
	}
	mbr := readFixture(t, f, 0, sector)
	table := readFixture(t, f, 2, tableBytes)
	recovery := table[2*entrySize:]
	if le.Uint32(mbr[458:]) != newSectors-1 ||
		le.Uint64(recovery[32:]) != destination || le.Uint64(recovery[40:]) != destination+2048 ||
		!bytes.Equal(table[:2*entrySize+32], oldTable[:2*entrySize+32]) ||
		!bytes.Equal(recovery[48:], oldTable[2*entrySize+48:]) {
		t.Fatal("unexpected GPT entries or protective MBR")
	}
	const end = newSectors - 1
	for _, want := range []struct{ current, alternate, entries uint64 }{{1, end, 2}, {end, 1, end - 32}} {
		h := readFixture(t, f, want.current, sector)
		entries := readFixture(t, f, want.entries, tableBytes)
		wantCRC := le.Uint32(h[16:])
		clear(h[16:20])
		if crc32.ChecksumIEEE(h[:92]) != wantCRC || crc32.ChecksumIEEE(entries) != le.Uint32(h[88:]) ||
			!bytes.Equal(entries, table) || le.Uint64(h[24:]) != want.current || le.Uint64(h[32:]) != want.alternate ||
			le.Uint64(h[72:]) != want.entries || le.Uint64(h[48:]) != end-33 {
			t.Errorf("GPT at LBA %d is invalid", want.current)
		}
	}
}

func TestRejectUnexpectedGPT(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func([]byte)
	}{
		{"no recovery", func(table []byte) { clear(table[2*entrySize : 3*entrySize]) }},
		{"extra recovery", func(table []byte) { copy(table[3*entrySize:], table[2*entrySize:3*entrySize]) }},
		{"recovery before APFS", func(table []byte) { le.PutUint64(table[2*entrySize+32:], 100) }},
		{"overlapping main container", func(table []byte) { le.PutUint64(table[entrySize+32:], 100) }},
		{"unknown fourth partition", func(table []byte) { table[3*entrySize] = 42 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture(t, tc.change)
			if _, err := readLayout(f, fixtureSectors*sector, 2*fixtureSectors*sector); err == nil {
				t.Fatal("accepted abnormal layout")
			}
		})
	}
	t.Run("insufficient room for Recovery", func(t *testing.T) {
		f := fixture(t, nil)
		if _, err := readLayout(f, fixtureSectors*sector, (fixtureSectors+4096)*sector); err == nil {
			t.Fatal("accepted insufficient growth")
		}
	})
	for _, lba := range []uint64{1, 2, fixtureSectors - 33, fixtureSectors - 1} {
		f := fixture(t, nil)
		writeFixture(t, f, lba, []byte{0xff})
		if _, err := readLayout(f, fixtureSectors*sector, 2*fixtureSectors*sector); err == nil {
			t.Errorf("accepted GPT corruption at LBA %d", lba)
		}
	}
}

package diskgrow

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

const (
	sector       = 512
	alignment    = 2048
	entrySize    = 128
	tableSectors = 32
	tableBytes   = tableSectors * sector
)

var (
	le           = binary.LittleEndian
	iscType      = [16]byte{0x61, 0x69, 0x64, 0x69, 0, 0x67, 0xaa, 0x11, 0xaa, 0x11, 0, 0x30, 0x65, 0x43, 0xec, 0xac}
	apfsType     = [16]byte{0xef, 0x57, 0x34, 0x7c, 0, 0, 0xaa, 0x11, 0xaa, 0x11, 0, 0x30, 0x65, 0x43, 0xec, 0xac}
	recoveryType = [16]byte{0x72, 0x76, 0x63, 0x52, 0, 0x79, 0xaa, 0x11, 0xaa, 0x11, 0, 0x30, 0x65, 0x43, 0xec, 0xac}
)

type layout struct {
	mbr, header, table                  []byte
	recovery                            []byte
	first, length, destination, sectors uint64
}

func checksumHeader(header []byte) uint32 {
	var copyOfHeader [92]byte
	copy(copyOfHeader[:], header)
	clear(copyOfHeader[16:20])
	return crc32.ChecksumIEEE(copyOfHeader[:])
}

func (g layout) makeHeader(current, alternate, entries, last uint64) []byte {
	h := bytes.Clone(g.header)
	le.PutUint64(h[24:], current)
	le.PutUint64(h[32:], alternate)
	le.PutUint64(h[48:], last)
	le.PutUint64(h[72:], entries)
	le.PutUint32(h[88:], crc32.ChecksumIEEE(g.table))
	le.PutUint32(h[16:], checksumHeader(h))
	return h
}

func readLayout(f io.ReaderAt, oldSize, newSize int64) (layout, error) {
	bad := errors.New("不支持的磁盘分区布局或 GPT 校验失败")
	if oldSize < 68*sector || newSize <= oldSize || oldSize%sector != 0 || newSize%sector != 0 {
		return layout{}, bad
	}
	old := uint64(oldSize / sector)
	g := layout{mbr: make([]byte, sector), header: make([]byte, sector), table: make([]byte, tableBytes), sectors: uint64(newSize / sector)}
	backup := make([]byte, sector)
	backupTable := make([]byte, tableBytes)
	for _, item := range []struct {
		data []byte
		lba  uint64
	}{{g.mbr, 0}, {g.header, 1}, {g.table, 2}, {backupTable, old - 33}, {backup, old - 1}} {
		if _, err := f.ReadAt(item.data, int64(item.lba)*sector); err != nil {
			return layout{}, err
		}
	}
	h := g.header
	firstUsable, lastUsable := le.Uint64(h[40:]), le.Uint64(h[48:])
	if g.mbr[510] != 0x55 || g.mbr[511] != 0xaa || g.mbr[450] != 0xee ||
		le.Uint32(g.mbr[454:]) != 1 || uint64(le.Uint32(g.mbr[458:])) != min(old-1, uint64(0xffffffff)) ||
		!allZero(g.mbr[462:510]) ||
		string(h[:8]) != "EFI PART" || le.Uint32(h[8:]) != 0x10000 || le.Uint32(h[12:]) != 92 ||
		le.Uint32(h[16:]) != checksumHeader(h) || le.Uint64(h[24:]) != 1 || le.Uint64(h[32:]) != old-1 ||
		firstUsable < 34 || firstUsable > lastUsable || lastUsable != old-34 ||
		le.Uint64(h[72:]) != 2 || le.Uint32(h[80:]) != tableBytes/entrySize || le.Uint32(h[84:]) != entrySize ||
		le.Uint32(h[88:]) != crc32.ChecksumIEEE(g.table) || !bytes.Equal(g.table, backupTable) ||
		!bytes.Equal(backup[:92], g.makeHeader(old-1, 1, old-33, lastUsable)[:92]) {
		return layout{}, bad
	}

	previousEnd := firstUsable - 1
	for i, kind := range [][16]byte{iscType, apfsType, recoveryType} {
		entry := g.table[i*entrySize : (i+1)*entrySize]
		first, last := le.Uint64(entry[32:]), le.Uint64(entry[40:])
		if !bytes.Equal(entry[:16], kind[:]) || first <= previousEnd || last < first || last > lastUsable {
			return layout{}, bad
		}
		previousEnd = last
	}
	for entry := 3 * entrySize; entry < len(g.table); entry += entrySize {
		if !allZero(g.table[entry : entry+16]) {
			return layout{}, bad
		}
	}
	g.recovery = g.table[2*entrySize : 3*entrySize]
	g.first = le.Uint64(g.recovery[32:])
	g.length = previousEnd - g.first + 1
	if uint64((newSize-oldSize)/sector) < g.length+2*alignment {
		return layout{}, errors.New("新增容量不足以搬移 Recovery 分区并保留对齐余量")
	}
	g.destination = (g.sectors - 33 - g.length) / alignment * alignment
	return g, nil
}

func allZero(data []byte) bool {
	return bytes.Count(data, []byte{0}) == len(data)
}

type writableImage interface {
	io.ReaderAt
	io.WriterAt
	Truncate(int64) error
	Sync() error
}

func (g layout) grow(f writableImage) error {
	if err := f.Truncate(int64(g.sectors) * sector); err != nil {
		return err
	}
	block := make([]byte, alignment*sector)
	for copied := uint64(0); copied < g.length; {
		sectors := min(g.length-copied, uint64(alignment))
		data := block[:sectors*sector]
		if _, err := f.ReadAt(data, int64(g.first+copied)*sector); err != nil {
			return fmt.Errorf("读取 Recovery: %w", err)
		}
		if !allZero(data) {
			if _, err := f.WriteAt(data, int64(g.destination+copied)*sector); err != nil {
				return fmt.Errorf("搬移 Recovery: %w", err)
			}
		}
		copied += sectors
	}
	le.PutUint64(g.recovery[32:], g.destination)
	le.PutUint64(g.recovery[40:], g.destination+g.length-1)
	end, last := g.sectors-1, g.sectors-34
	le.PutUint32(g.mbr[458:], uint32(min(end, uint64(0xffffffff))))
	for _, item := range []struct {
		data []byte
		lba  uint64
	}{
		{g.table, end - tableSectors}, {g.makeHeader(end, 1, end-tableSectors, last), end},
		{g.table, 2}, {g.makeHeader(1, end, 2, last), 1}, {g.mbr, 0},
	} {
		if _, err := f.WriteAt(item.data, int64(item.lba)*sector); err != nil {
			return fmt.Errorf("重写 GPT: %w", err)
		}
	}
	return f.Sync()
}

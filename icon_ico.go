package main

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	icoHeaderSize = 6
	icoDirSize    = 16
)

// selectICOEntry parses an ICO container and returns the raw image payload
// (PNG or DIB) whose width best matches targetSize. It chooses the smallest
// entry with width >= targetSize, or the largest available entry if all are smaller.
func selectICOEntry(ico []byte, targetSize int) ([]byte, error) {
	if len(ico) < icoHeaderSize {
		return nil, errors.New("ico data too short for header")
	}
	reserved := binary.LittleEndian.Uint16(ico[0:2])
	typ := binary.LittleEndian.Uint16(ico[2:4])
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if reserved != 0 || typ != 1 || count == 0 {
		return nil, fmt.Errorf("invalid ico header: reserved=%d type=%d count=%d", reserved, typ, count)
	}
	dirEnd := icoHeaderSize + count*icoDirSize
	if len(ico) < dirEnd {
		return nil, errors.New("ico data too short for directory entries")
	}

	type entry struct {
		width  int
		offset int
		size   int
	}

	var bestAbove *entry
	var largest *entry

	for i := 0; i < count; i++ {
		off := icoHeaderSize + i*icoDirSize
		w := int(ico[off])
		if w == 0 {
			w = 256
		}
		bytesInRes := int(binary.LittleEndian.Uint32(ico[off+8 : off+12]))
		imageOffset := int(binary.LittleEndian.Uint32(ico[off+12 : off+16]))
		if bytesInRes <= 0 || imageOffset < dirEnd || imageOffset+bytesInRes > len(ico) {
			return nil, fmt.Errorf("ico entry %d has invalid range [%d, %d)", i, imageOffset, imageOffset+bytesInRes)
		}

		cur := entry{width: w, offset: imageOffset, size: bytesInRes}
		if largest == nil || cur.width > largest.width {
			c := cur
			largest = &c
		}
		if cur.width >= targetSize && (bestAbove == nil || cur.width < bestAbove.width) {
			c := cur
			bestAbove = &c
		}
	}

	chosen := bestAbove
	if chosen == nil {
		chosen = largest
	}
	if chosen == nil {
		return nil, errors.New("no ico entries found")
	}
	return ico[chosen.offset : chosen.offset+chosen.size], nil
}

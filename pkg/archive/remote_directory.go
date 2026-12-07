package archive

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"io"

	"github.com/pkg/errors"
)

const (
	directoryHeaderSig   = 0x02014b50
	directoryEndSig      = 0x06054b50
	directory64LocSig    = 0x07064b50
	directory64EndSig    = 0x06064b50
	directoryHeaderLen   = 46
	directoryEndLen      = 22
	directory64LocLen    = 20
	directory64EndLen    = 56
	maxUncountedRecords  = 0xffff
	initialHeaderReadCap = 64 << 10
)

type remoteDirectory struct {
	records uint64
	start   int64
	end     int64
}

func openRemoteZIP(ctx context.Context, rdr *remoteZIPAdapter, size int64, password string, options *ZIPOptions) (Archive, error) {
	rdr.openContext = ctx
	if _, err := rdr.prefetchDirectory(); err != nil {
		return nil, err
	}
	return finishOpenRemoteZIP(rdr, size, password, options)
}

func finishOpenRemoteZIP(rdr *remoteZIPAdapter, size int64, password string, options *ZIPOptions) (Archive, error) {
	zr, err := zip.NewReader(rdr, size)
	if err != nil {
		return nil, err
	}
	rdr.makeReady()

	cfg := GoZIPArchiveConfig{
		Size:          size,
		MinimizeReads: true,
		Password:      password,
	}
	if options != nil {
		cfg.ZIPOptions = *options
	}
	return newGoZIPArchive(zr, rdr.Close, cfg), nil
}

func (r *remoteZIPAdapter) fetchExactRange(offset, length int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(r.context(), r.timeout)
	defer cancel()

	rc, err := r.rdr.ReadRange(ctx, offset, length)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	buf := make([]byte, length)
	if _, err := io.ReadFull(rc, buf); err != nil {
		return nil, err
	}
	r.opening = append(r.opening, openingRange{offset: offset, data: buf})
	return buf, nil
}

func (r *remoteZIPAdapter) prefetchDirectory() (bool, error) {
	size := r.rdr.Size()
	if size < directoryEndLen {
		return false, nil // Leave short archives to zip.NewReader.
	}
	if r.cacheAll() {
		// Force the single full-object read now via ReadAt and verify any
		// ZIP64 claim against the bytes actually present.
		var probe [1]byte
		if _, err := r.ReadAt(probe[:], 0); err != nil && err != io.EOF {
			return false, err
		}
		dir, ok, err := r.locateDirectory(r.completeBytes, 0)
		if err != nil || !ok {
			return ok, err
		}
		if dir.records > maxUncountedRecords {
			count := countHeadersInSlice(r.completeBytes[dir.start:dir.end])
			if dir.records > max(count, maxUncountedRecords) {
				return true, errors.Wrapf(zip.ErrFormat, "%d entries claimed by a central directory holding %d", dir.records, count)
			}
		}
		return true, nil
	}

	tailOffset := size - r.zipTailSize
	tail, err := r.fetchExactRange(tailOffset, r.zipTailSize)
	if err != nil {
		return false, err
	}
	r.zipTail = tail

	dir, ok, err := r.locateDirectory(tail, tailOffset)
	if err != nil || !ok {
		return ok, err
	}

	// Fetch the portion of the central directory before the cached tail in one
	// streaming request, growing the buffer as headers arrive so an exaggerated
	// directory size does not preallocate gigabytes.
	var prefix []byte
	if dir.start < tailOffset {
		prefix, err = r.readDirectoryPrefix(dir.start, tailOffset-dir.start)
		if err != nil {
			return true, err
		}
	}

	if dir.records > maxUncountedRecords {
		count := countHeadersAcross(prefix, tail, dir.start, tailOffset, dir.end)
		if dir.records > max(count, maxUncountedRecords) {
			return true, errors.Wrapf(zip.ErrFormat, "%d entries claimed by a central directory holding %d", dir.records, count)
		}
	}
	return true, nil
}

func (r *remoteZIPAdapter) readDirectoryPrefix(offset, length int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(r.context(), r.timeout)
	defer cancel()

	rc, err := r.rdr.ReadRange(ctx, offset, length)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	capHint := min(length, initialHeaderReadCap)
	buf := make([]byte, 0, capHint)
	var chunk [32 << 10]byte
	var total int64
	for total < length {
		want := min(int64(len(chunk)), length-total)
		n, rerr := rc.Read(chunk[:want])
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			total += int64(n)
		}
		if rerr != nil {
			if rerr == io.EOF && total == length {
				break
			}
			if rerr == io.EOF {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, rerr
		}
	}
	r.opening = append(r.opening, openingRange{offset: offset, data: buf})
	return buf, nil
}

func findEOCDInTail(b []byte) int {
	for i := len(b) - directoryEndLen; i >= 0; i-- {
		if b[i] == 'P' && b[i+1] == 'K' && b[i+2] == 0x05 && b[i+3] == 0x06 {
			commentLen := int(binary.LittleEndian.Uint16(b[i+20:]))
			if i+directoryEndLen+commentLen <= len(b) {
				return i
			}
		}
	}
	return -1
}

func (r *remoteZIPAdapter) locateDirectory(tail []byte, tailOffset int64) (remoteDirectory, bool, error) {
	idx := findEOCDInTail(tail)
	if idx < 0 {
		return remoteDirectory{}, false, nil
	}
	eocdOff := tailOffset + int64(idx)
	eocd := tail[idx:]
	records := uint64(binary.LittleEndian.Uint16(eocd[10:]))
	dirSize := uint64(binary.LittleEndian.Uint32(eocd[12:]))
	dirOffset := uint64(binary.LittleEndian.Uint32(eocd[16:]))
	dirEnd := eocdOff

	// Check for ZIP64 locator immediately preceding EOCD.
	if eocdOff >= directory64LocLen {
		var loc []byte
		if idx >= directory64LocLen {
			loc = tail[idx-directory64LocLen : idx]
		} else if fetched, err := r.fetchExactRange(eocdOff-directory64LocLen, directory64LocLen); err == nil {
			loc = fetched
		}
		if len(loc) == directory64LocLen && binary.LittleEndian.Uint32(loc) == directory64LocSig {
			disk := binary.LittleEndian.Uint32(loc[4:])
			 end64Off := binary.LittleEndian.Uint64(loc[8:])
			disks := binary.LittleEndian.Uint32(loc[16:])
			if disk == 0 && (disks == 1 || disks == 0) && end64Off <= uint64(eocdOff-directory64LocLen) && uint64(eocdOff-directory64LocLen)-end64Off >= directory64EndLen {
				var rec64 []byte
				if int64(end64Off) >= tailOffset {
					rel := int(int64(end64Off) - tailOffset)
					rec64 = tail[rel : rel+directory64EndLen]
				} else if fetched, err := r.fetchExactRange(int64(end64Off), directory64EndLen); err == nil {
					rec64 = fetched
				}
				if len(rec64) == directory64EndLen && binary.LittleEndian.Uint32(rec64) == directory64EndSig {
					records = binary.LittleEndian.Uint64(rec64[32:])
					dirSize = binary.LittleEndian.Uint64(rec64[40:])
					dirOffset = binary.LittleEndian.Uint64(rec64[48:])
					dirEnd = int64(end64Off)
				}
			}
		}
	}

	var start int64
	if dirSize <= uint64(dirEnd) {
		start = dirEnd - int64(dirSize)
	} else if dirOffset < uint64(dirEnd) {
		start = int64(dirOffset)
	} else {
		return remoteDirectory{records: records, start: dirEnd, end: dirEnd}, true, nil
	}

	// Mirror Go's baseOffset fallback when dirOffset points to a valid header
	// different from dirEnd - dirSize (e.g. prepended stub or inaccurate dirSize).
	if int64(dirOffset) != start && dirOffset < uint64(dirEnd) && uint64(dirEnd)-dirOffset >= directoryHeaderLen {
		var hdr []byte
		if int64(dirOffset) >= tailOffset {
			rel := int(int64(dirOffset) - tailOffset)
			hdr = tail[rel : rel+4]
		} else if fetched, err := r.fetchExactRange(int64(dirOffset), 4); err == nil {
			hdr = fetched
		}
		if len(hdr) == 4 && binary.LittleEndian.Uint32(hdr) == directoryHeaderSig {
			start = int64(dirOffset)
		}
	}

	return remoteDirectory{records: records, start: start, end: dirEnd}, true, nil
}

func countHeadersInSlice(b []byte) uint64 {
	var count uint64
	for len(b) >= directoryHeaderLen {
		if binary.LittleEndian.Uint32(b) != directoryHeaderSig {
			break
		}
		nameLen := int(binary.LittleEndian.Uint16(b[28:]))
		extraLen := int(binary.LittleEndian.Uint16(b[30:]))
		commentLen := int(binary.LittleEndian.Uint16(b[32:]))
		step := directoryHeaderLen + nameLen + extraLen + commentLen
		if step > len(b) {
			break
		}
		count++
		b = b[step:]
	}
	return count
}

func countHeadersAcross(prefix, tail []byte, start, tailOffset, end int64) uint64 {
	totalLen := end - start
	if totalLen < directoryHeaderLen {
		return 0
	}
	readByte := func(pos int64) (byte, bool) {
		abs := start + pos
		if abs < tailOffset {
			idx := abs - start
			if idx < 0 || idx >= int64(len(prefix)) {
				return 0, false
			}
			return prefix[idx], true
		}
		idx := abs - tailOffset
		if idx < 0 || idx >= int64(len(tail)) {
			return 0, false
		}
		return tail[idx], true
	}
	readHdr := func(pos int64, dst []byte) bool {
		for i := range dst {
			b, ok := readByte(pos + int64(i))
			if !ok {
				return false
			}
			dst[i] = b
		}
		return true
	}

	var count uint64
	var pos int64
	var hdr [directoryHeaderLen]byte
	for pos+directoryHeaderLen <= totalLen {
		if !readHdr(pos, hdr[:]) {
			break
		}
		if binary.LittleEndian.Uint32(hdr[:]) != directoryHeaderSig {
			break
		}
		nameLen := int64(binary.LittleEndian.Uint16(hdr[28:]))
		extraLen := int64(binary.LittleEndian.Uint16(hdr[30:]))
		commentLen := int64(binary.LittleEndian.Uint16(hdr[32:]))
		step := directoryHeaderLen + nameLen + extraLen + commentLen
		if pos+step > totalLen {
			break
		}
		count++
		pos += step
	}
	return count
}

package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrUnsupportedLayout indicates a container layout that the pure-Go remuxer does not handle.
var ErrUnsupportedLayout = errors.New("unsupported container layout for pure-Go remux")

// Remux merges separate video and audio files into outputPath without re-encoding
// using the built-in pure-Go MP4 (classic + fragmented fMP4) and WebM remuxers.
func Remux(_ context.Context, videoPath, audioPath, outputPath string) error {
	ext := strings.ToLower(filepath.Ext(outputPath))
	tmpOut := outputPath + ".remux.tmp" + ext
	_ = os.Remove(tmpOut)
	defer os.Remove(tmpOut)

	switch ext {
	case ".mp4", ".m4v", ".mov":
		if err := RemuxMP4(videoPath, audioPath, tmpOut); err != nil {
			return fmt.Errorf("pure-Go MP4 remux failed: %w", err)
		}
		if err := os.Rename(tmpOut, outputPath); err != nil {
			return fmt.Errorf("finalize remuxed mp4: %w", err)
		}
		return nil
	case ".webm":
		if err := RemuxWebM(videoPath, audioPath, tmpOut); err != nil {
			return fmt.Errorf("pure-Go WebM remux failed: %w", err)
		}
		if err := os.Rename(tmpOut, outputPath); err != nil {
			return fmt.Errorf("finalize remuxed webm: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedLayout, ext)
	}
}

// ---------------------------------------------------------------------------
// Pure-Go MP4 (ISO BMFF) Track Merger
// ---------------------------------------------------------------------------

type mp4Box struct {
	typ           string
	offset        int64 // file offset of box start
	size          int64 // total box size including header
	headerSize    int64 // 8 or 16
	payloadOffset int64 // offset + headerSize
	payloadSize   int64 // size - headerSize
}

func scanMP4TopBoxes(f *os.File) ([]mp4Box, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := st.Size()
	var boxes []mp4Box
	var pos int64
	var hdr [16]byte
	for pos+8 <= fileSize {
		if _, err := f.ReadAt(hdr[:8], pos); err != nil {
			return nil, err
		}
		sz := int64(binary.BigEndian.Uint32(hdr[0:4]))
		typ := string(hdr[4:8])
		hSize := int64(8)
		if sz == 1 {
			if pos+16 > fileSize {
				return nil, fmt.Errorf("truncated 64-bit mp4 box %q", typ)
			}
			if _, err := f.ReadAt(hdr[8:16], pos+8); err != nil {
				return nil, err
			}
			sz = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hSize = 16
		} else if sz == 0 {
			sz = fileSize - pos
		}
		if sz < hSize || pos+sz > fileSize {
			return nil, fmt.Errorf("invalid mp4 box %q size %d at %d", typ, sz, pos)
		}
		boxes = append(boxes, mp4Box{
			typ:           typ,
			offset:        pos,
			size:          sz,
			headerSize:    hSize,
			payloadOffset: pos + hSize,
			payloadSize:   sz - hSize,
		})
		pos += sz
	}
	return boxes, nil
}

type memBox struct {
	typ     string
	payload []byte
}

func parseMemBoxes(data []byte) ([]memBox, error) {
	var out []memBox
	pos := 0
	for pos+8 <= len(data) {
		sz := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		typ := string(data[pos+4 : pos+8])
		hSize := 8
		if sz == 1 {
			if pos+16 > len(data) {
				return nil, fmt.Errorf("truncated 64-bit box %q", typ)
			}
			sz = int(binary.BigEndian.Uint64(data[pos+8 : pos+16]))
			hSize = 16
		} else if sz == 0 {
			sz = len(data) - pos
		}
		if sz < hSize || pos+sz > len(data) {
			return nil, fmt.Errorf("invalid child box %q size %d", typ, sz)
		}
		payload := make([]byte, sz-hSize)
		copy(payload, data[pos+hSize:pos+sz])
		out = append(out, memBox{typ: typ, payload: payload})
		pos += sz
	}
	return out, nil
}

func encodeMemBox(typ string, payload []byte) []byte {
	total := 8 + len(payload)
	buf := make([]byte, total)
	binary.BigEndian.PutUint32(buf[0:4], uint32(total))
	copy(buf[4:8], typ[:4])
	copy(buf[8:], payload)
	return buf
}

func encodeMemBoxes(boxes []memBox) []byte {
	var total int
	for _, b := range boxes {
		total += 8 + len(b.payload)
	}
	buf := make([]byte, 0, total)
	for _, b := range boxes {
		buf = append(buf, encodeMemBox(b.typ, b.payload)...)
	}
	return buf
}

type mp4Fragment struct {
	moof mp4Box
	mdat mp4Box
}

type mp4Parsed struct {
	ftyp        *mp4Box
	moov        *mp4Box
	classicMdat *mp4Box
	fragments   []mp4Fragment
}

func parseMP4Layout(boxes []mp4Box) mp4Parsed {
	var p mp4Parsed
	for i := 0; i < len(boxes); i++ {
		switch boxes[i].typ {
		case "ftyp":
			if p.ftyp == nil {
				p.ftyp = &boxes[i]
			}
		case "moov":
			if p.moov == nil {
				p.moov = &boxes[i]
			}
		case "moof":
			// Pair moof with its following mdat (skipping optional free/skip/sidx boxes).
			for j := i + 1; j < len(boxes); j++ {
				if boxes[j].typ == "mdat" {
					p.fragments = append(p.fragments, mp4Fragment{
						moof: boxes[i],
						mdat: boxes[j],
					})
					i = j
					break
				}
				if boxes[j].typ == "moof" {
					i = j - 1
					break
				}
			}
		case "mdat":
			if len(p.fragments) == 0 && p.classicMdat == nil {
				p.classicMdat = &boxes[i]
			}
		}
	}
	return p
}

// RemuxMP4 merges an MP4 video file and an MP4/M4A audio file into outputPath in pure Go.
// Supports classic MP4 (faststart layout), fragmented MP4 (fMP4 moof/mdat as used by YouTube DASH),
// and mixed classic + fragmented inputs.
func RemuxMP4(videoPath, audioPath, outputPath string) error {
	vf, err := os.Open(videoPath)
	if err != nil {
		return err
	}
	defer vf.Close()

	af, err := os.Open(audioPath)
	if err != nil {
		return err
	}
	defer af.Close()

	vBoxes, err := scanMP4TopBoxes(vf)
	if err != nil {
		return fmt.Errorf("scan video mp4: %w", err)
	}
	aBoxes, err := scanMP4TopBoxes(af)
	if err != nil {
		return fmt.Errorf("scan audio mp4: %w", err)
	}

	vParsed := parseMP4Layout(vBoxes)
	aParsed := parseMP4Layout(aBoxes)
	if vParsed.moov == nil || aParsed.moov == nil {
		return ErrUnsupportedLayout
	}

	var ftypRaw []byte
	if vParsed.ftyp != nil {
		ftypRaw = make([]byte, vParsed.ftyp.size)
		if _, err := vf.ReadAt(ftypRaw, vParsed.ftyp.offset); err != nil {
			return err
		}
	} else {
		ftypRaw = encodeMemBox("ftyp", []byte("isom\x00\x00\x02\x00isomiso2iso5mp41"))
	}

	vMoovData := make([]byte, vParsed.moov.payloadSize)
	if _, err := vf.ReadAt(vMoovData, vParsed.moov.payloadOffset); err != nil {
		return err
	}
	aMoovData := make([]byte, aParsed.moov.payloadSize)
	if _, err := af.ReadAt(aMoovData, aParsed.moov.payloadOffset); err != nil {
		return err
	}

	vChildren, err := parseMemBoxes(vMoovData)
	if err != nil {
		return err
	}
	aChildren, err := parseMemBoxes(aMoovData)
	if err != nil {
		return err
	}

	var (
		vMvhd     *memBox
		aMvhd     *memBox
		vMvex     *memBox
		aMvex     *memBox
		vTraks    []memBox
		aTraks    []memBox
		otherMeta []memBox
	)
	for _, b := range vChildren {
		switch b.typ {
		case "mvex":
			cp := b
			vMvex = &cp
		case "mvhd":
			cp := b
			vMvhd = &cp
		case "trak":
			vTraks = append(vTraks, b)
		case "udta", "meta":
			otherMeta = append(otherMeta, b)
		}
	}
	for _, b := range aChildren {
		switch b.typ {
		case "mvex":
			cp := b
			aMvex = &cp
		case "mvhd":
			cp := b
			aMvhd = &cp
		case "trak":
			aTraks = append(aTraks, b)
		}
	}
	if vMvhd == nil || len(vTraks) == 0 || len(aTraks) == 0 {
		return ErrUnsupportedLayout
	}

	// Assign sequential track IDs to audio tracks after max video track ID.
	var maxID uint32
	vTrackTimescales := make(map[uint32]uint32, len(vTraks))
	vTrackIDs := make([]uint32, 0, len(vTraks))
	for _, tr := range vTraks {
		if id, ok := readTrakID(tr.payload); ok {
			vTrackIDs = append(vTrackIDs, id)
			if id > maxID {
				maxID = id
			}
			if ts := readTrakTimescale(tr.payload); ts > 0 {
				vTrackTimescales[id] = ts
			}
		}
	}
	nextID := maxID + 1
	aIDMap := make(map[uint32]uint32, len(aTraks))
	aTrackTimescales := make(map[uint32]uint32, len(aTraks))
	aTrackNewIDs := make([]uint32, 0, len(aTraks))
	for i := range aTraks {
		oldID, _ := readTrakID(aTraks[i].payload)
		updated, err := setTrakID(aTraks[i].payload, nextID)
		if err != nil {
			return err
		}
		aTraks[i].payload = updated
		aIDMap[oldID] = nextID
		aTrackNewIDs = append(aTrackNewIDs, nextID)
		if ts := readTrakTimescale(aTraks[i].payload); ts > 0 {
			aTrackTimescales[nextID] = ts
		}
		nextID++
	}

	// Update mvhd next_track_ID and duration (max of video and audio).
	if err := updateMvhd(vMvhd, aMvhd, nextID); err != nil {
		return err
	}

	isFragmented := len(vParsed.fragments) > 0 || len(aParsed.fragments) > 0 || vMvex != nil || aMvex != nil
	if !isFragmented {
		if vParsed.classicMdat == nil || aParsed.classicMdat == nil {
			return ErrUnsupportedLayout
		}
		return writeClassicMP4(vf, af, outputPath, ftypRaw, *vMvhd, vTraks, aTraks, otherMeta, vParsed.classicMdat, aParsed.classicMdat)
	}

	// Build merged mvex box combining trex (and max mehd) from both inputs.
	mergedMvex, err := buildMergedMvex(vMvex, aMvex, vMvhd, aMvhd, vTrackIDs, aTrackNewIDs, aIDMap, len(vParsed.fragments) > 0, len(aParsed.fragments) > 0)
	if err != nil {
		return err
	}

	return writeFragmentedMP4(
		vf, af, outputPath, ftypRaw, *vMvhd, vTraks, aTraks, mergedMvex, otherMeta,
		vParsed, aParsed, aIDMap, vTrackTimescales, aTrackTimescales,
	)
}

func writeClassicMP4(
	vf, af *os.File,
	outputPath string,
	ftypRaw []byte,
	vMvhd memBox,
	vTraks, aTraks, otherMeta []memBox,
	vMdat, aMdat *mp4Box,
) error {
	vMdatHdrSize := mdatHeaderSize(vMdat.payloadSize)
	aMdatHdrSize := mdatHeaderSize(aMdat.payloadSize)

	forceCo64 := false
	var finalMoov []byte
	for attempt := 0; attempt < 2; attempt++ {
		dryVTraks := make([]memBox, len(vTraks))
		for i, tr := range vTraks {
			p, _, err := shiftTrakOffsets(tr.payload, 0, forceCo64)
			if err != nil {
				return err
			}
			dryVTraks[i] = memBox{typ: "trak", payload: p}
		}
		dryATraks := make([]memBox, len(aTraks))
		for i, tr := range aTraks {
			p, _, err := shiftTrakOffsets(tr.payload, 0, forceCo64)
			if err != nil {
				return err
			}
			dryATraks[i] = memBox{typ: "trak", payload: p}
		}

		moovChildren := make([]memBox, 0, 1+len(dryVTraks)+len(dryATraks)+len(otherMeta))
		moovChildren = append(moovChildren, vMvhd)
		moovChildren = append(moovChildren, dryVTraks...)
		moovChildren = append(moovChildren, dryATraks...)
		moovChildren = append(moovChildren, otherMeta...)
		moovSize := int64(len(encodeMemBox("moov", encodeMemBoxes(moovChildren))))

		newVMdatPayloadOffset := int64(len(ftypRaw)) + moovSize + vMdatHdrSize
		newAMdatPayloadOffset := newVMdatPayloadOffset + vMdat.payloadSize + aMdatHdrSize

		vDelta := newVMdatPayloadOffset - vMdat.payloadOffset
		aDelta := newAMdatPayloadOffset - aMdat.payloadOffset

		overflow := false
		realVTraks := make([]memBox, len(vTraks))
		for i, tr := range vTraks {
			p, ov, err := shiftTrakOffsets(tr.payload, vDelta, forceCo64)
			if err != nil {
				return err
			}
			if ov {
				overflow = true
			}
			realVTraks[i] = memBox{typ: "trak", payload: p}
		}
		realATraks := make([]memBox, len(aTraks))
		for i, tr := range aTraks {
			p, ov, err := shiftTrakOffsets(tr.payload, aDelta, forceCo64)
			if err != nil {
				return err
			}
			if ov {
				overflow = true
			}
			realATraks[i] = memBox{typ: "trak", payload: p}
		}

		if overflow && !forceCo64 {
			forceCo64 = true
			continue
		}

		finalChildren := make([]memBox, 0, 1+len(realVTraks)+len(realATraks)+len(otherMeta))
		finalChildren = append(finalChildren, vMvhd)
		finalChildren = append(finalChildren, realVTraks...)
		finalChildren = append(finalChildren, realATraks...)
		finalChildren = append(finalChildren, otherMeta...)
		finalMoov = encodeMemBox("moov", encodeMemBoxes(finalChildren))
		break
	}

	out, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := out.Write(ftypRaw); err != nil {
		return err
	}
	if _, err := out.Write(finalMoov); err != nil {
		return err
	}

	if err := writeMdatHeader(out, vMdat.payloadSize); err != nil {
		return err
	}
	if _, err := vf.Seek(vMdat.payloadOffset, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.CopyN(out, vf, vMdat.payloadSize); err != nil {
		return err
	}

	if err := writeMdatHeader(out, aMdat.payloadSize); err != nil {
		return err
	}
	if _, err := af.Seek(aMdat.payloadOffset, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.CopyN(out, af, aMdat.payloadSize); err != nil {
		return err
	}

	return out.Sync()
}

type taggedMP4Fragment struct {
	file      *os.File
	frag      mp4Fragment
	moofData  []byte
	isAudio   bool
	decodeSec float64
	orderIdx  int
}

func writeFragmentedMP4(
	vf, af *os.File,
	outputPath string,
	ftypRaw []byte,
	vMvhd memBox,
	vTraks, aTraks []memBox,
	mergedMvex memBox,
	otherMeta []memBox,
	vParsed, aParsed mp4Parsed,
	aIDMap map[uint32]uint32,
	vTrackTimescales, aTrackTimescales map[uint32]uint32,
) error {
	// Build moov (shifting stco/co64 offsets if either side also has a classic mdat).
	var finalMoov []byte
	if vParsed.classicMdat != nil || aParsed.classicMdat != nil {
		forceCo64 := false
		for attempt := 0; attempt < 2; attempt++ {
			dryVTraks := make([]memBox, len(vTraks))
			for i, tr := range vTraks {
				if vParsed.classicMdat != nil {
					p, _, err := shiftTrakOffsets(tr.payload, 0, forceCo64)
					if err != nil {
						return err
					}
					dryVTraks[i] = memBox{typ: "trak", payload: p}
				} else {
					dryVTraks[i] = tr
				}
			}
			dryATraks := make([]memBox, len(aTraks))
			for i, tr := range aTraks {
				if aParsed.classicMdat != nil {
					p, _, err := shiftTrakOffsets(tr.payload, 0, forceCo64)
					if err != nil {
						return err
					}
					dryATraks[i] = memBox{typ: "trak", payload: p}
				} else {
					dryATraks[i] = tr
				}
			}

			moovChildren := make([]memBox, 0, 2+len(dryVTraks)+len(dryATraks)+len(otherMeta))
			moovChildren = append(moovChildren, vMvhd)
			moovChildren = append(moovChildren, dryVTraks...)
			moovChildren = append(moovChildren, dryATraks...)
			moovChildren = append(moovChildren, mergedMvex)
			moovChildren = append(moovChildren, otherMeta...)
			moovSize := int64(len(encodeMemBox("moov", encodeMemBoxes(moovChildren))))

			cursor := int64(len(ftypRaw)) + moovSize
			var vDelta, aDelta int64
			if vParsed.classicMdat != nil {
				hdr := mdatHeaderSize(vParsed.classicMdat.payloadSize)
				vDelta = (cursor + hdr) - vParsed.classicMdat.payloadOffset
				cursor += hdr + vParsed.classicMdat.payloadSize
			}
			if aParsed.classicMdat != nil {
				hdr := mdatHeaderSize(aParsed.classicMdat.payloadSize)
				aDelta = (cursor + hdr) - aParsed.classicMdat.payloadOffset
				cursor += hdr + aParsed.classicMdat.payloadSize
			}

			overflow := false
			realVTraks := make([]memBox, len(vTraks))
			for i, tr := range vTraks {
				if vParsed.classicMdat != nil {
					p, ov, err := shiftTrakOffsets(tr.payload, vDelta, forceCo64)
					if err != nil {
						return err
					}
					if ov {
						overflow = true
					}
					realVTraks[i] = memBox{typ: "trak", payload: p}
				} else {
					realVTraks[i] = tr
				}
			}
			realATraks := make([]memBox, len(aTraks))
			for i, tr := range aTraks {
				if aParsed.classicMdat != nil {
					p, ov, err := shiftTrakOffsets(tr.payload, aDelta, forceCo64)
					if err != nil {
						return err
					}
					if ov {
						overflow = true
					}
					realATraks[i] = memBox{typ: "trak", payload: p}
				} else {
					realATraks[i] = tr
				}
			}

			if overflow && !forceCo64 {
				forceCo64 = true
				continue
			}

			finalChildren := make([]memBox, 0, 2+len(realVTraks)+len(realATraks)+len(otherMeta))
			finalChildren = append(finalChildren, vMvhd)
			finalChildren = append(finalChildren, realVTraks...)
			finalChildren = append(finalChildren, realATraks...)
			finalChildren = append(finalChildren, mergedMvex)
			finalChildren = append(finalChildren, otherMeta...)
			finalMoov = encodeMemBox("moov", encodeMemBoxes(finalChildren))
			break
		}
	} else {
		finalChildren := make([]memBox, 0, 2+len(vTraks)+len(aTraks)+len(otherMeta))
		finalChildren = append(finalChildren, vMvhd)
		finalChildren = append(finalChildren, vTraks...)
		finalChildren = append(finalChildren, aTraks...)
		finalChildren = append(finalChildren, mergedMvex)
		finalChildren = append(finalChildren, otherMeta...)
		finalMoov = encodeMemBox("moov", encodeMemBoxes(finalChildren))
	}

	// Collect all fragments from video and audio and sort chronologically by tfdt.
	allFrags := make([]taggedMP4Fragment, 0, len(vParsed.fragments)+len(aParsed.fragments))
	for idx, f := range vParsed.fragments {
		data := make([]byte, f.moof.payloadSize)
		if _, err := vf.ReadAt(data, f.moof.payloadOffset); err != nil {
			return fmt.Errorf("read video moof: %w", err)
		}
		sec := extractMoofDecodeSec(data, false, nil, vTrackTimescales, float64(idx))
		allFrags = append(allFrags, taggedMP4Fragment{
			file:      vf,
			frag:      f,
			moofData:  data,
			isAudio:   false,
			decodeSec: sec,
			orderIdx:  idx,
		})
	}
	for idx, f := range aParsed.fragments {
		data := make([]byte, f.moof.payloadSize)
		if _, err := af.ReadAt(data, f.moof.payloadOffset); err != nil {
			return fmt.Errorf("read audio moof: %w", err)
		}
		sec := extractMoofDecodeSec(data, true, aIDMap, aTrackTimescales, float64(idx))
		allFrags = append(allFrags, taggedMP4Fragment{
			file:      af,
			frag:      f,
			moofData:  data,
			isAudio:   true,
			decodeSec: sec,
			orderIdx:  idx,
		})
	}

	sort.SliceStable(allFrags, func(i, j int) bool {
		if allFrags[i].decodeSec != allFrags[j].decodeSec {
			return allFrags[i].decodeSec < allFrags[j].decodeSec
		}
		if allFrags[i].isAudio != allFrags[j].isAudio {
			return !allFrags[i].isAudio
		}
		return allFrags[i].orderIdx < allFrags[j].orderIdx
	})

	out, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer out.Close()

	var curOffset int64
	if _, err := out.Write(ftypRaw); err != nil {
		return err
	}
	curOffset += int64(len(ftypRaw))

	if _, err := out.Write(finalMoov); err != nil {
		return err
	}
	curOffset += int64(len(finalMoov))

	// Write classic mdat(s) if either input was non-fragmented.
	if vParsed.classicMdat != nil {
		if err := writeMdatHeader(out, vParsed.classicMdat.payloadSize); err != nil {
			return err
		}
		if _, err := vf.Seek(vParsed.classicMdat.payloadOffset, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(out, vf, vParsed.classicMdat.payloadSize); err != nil {
			return err
		}
		curOffset += mdatHeaderSize(vParsed.classicMdat.payloadSize) + vParsed.classicMdat.payloadSize
	}
	if aParsed.classicMdat != nil {
		if err := writeMdatHeader(out, aParsed.classicMdat.payloadSize); err != nil {
			return err
		}
		if _, err := af.Seek(aParsed.classicMdat.payloadOffset, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(out, af, aParsed.classicMdat.payloadSize); err != nil {
			return err
		}
		curOffset += mdatHeaderSize(aParsed.classicMdat.payloadSize) + aParsed.classicMdat.payloadSize
	}

	// Stream interleaved moof + mdat fragments with rewritten sequence numbers & track IDs.
	for i, tf := range allFrags {
		rewrittenPayload, err := rewriteMoofPayload(
			tf.moofData, uint32(i+1), tf.isAudio, aIDMap, curOffset, tf.frag.moof, tf.frag.mdat,
		)
		if err != nil {
			return fmt.Errorf("rewrite moof %d: %w", i+1, err)
		}
		moofBox := encodeMemBox("moof", rewrittenPayload)
		if _, err := out.Write(moofBox); err != nil {
			return err
		}
		curOffset += int64(len(moofBox))

		if _, err := tf.file.Seek(tf.frag.mdat.offset, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(out, tf.file, tf.frag.mdat.size); err != nil {
			return err
		}
		curOffset += tf.frag.mdat.size
	}

	return out.Sync()
}

func readTrakTimescale(trakPayload []byte) uint32 {
	children, err := parseMemBoxes(trakPayload)
	if err != nil {
		return 0
	}
	for _, b := range children {
		if b.typ != "mdia" {
			continue
		}
		mdiaKids, err := parseMemBoxes(b.payload)
		if err != nil {
			return 0
		}
		for _, m := range mdiaKids {
			if m.typ != "mdhd" || len(m.payload) < 16 {
				continue
			}
			version := m.payload[0]
			if version == 0 && len(m.payload) >= 16 {
				return binary.BigEndian.Uint32(m.payload[12:16])
			}
			if version == 1 && len(m.payload) >= 24 {
				return binary.BigEndian.Uint32(m.payload[20:24])
			}
		}
	}
	return 0
}

func defaultTrexBox(trackID uint32) memBox {
	p := make([]byte, 24)
	binary.BigEndian.PutUint32(p[4:8], trackID)
	binary.BigEndian.PutUint32(p[8:12], 1) // default_sample_description_index
	return memBox{typ: "trex", payload: p}
}

func readMehdDuration(payload []byte) (uint64, bool) {
	if len(payload) < 8 {
		return 0, false
	}
	version := payload[0]
	if version == 0 && len(payload) >= 8 {
		return uint64(binary.BigEndian.Uint32(payload[4:8])), true
	}
	if version == 1 && len(payload) >= 12 {
		return binary.BigEndian.Uint64(payload[4:12]), true
	}
	return 0, false
}

func buildMergedMvex(
	vMvex, aMvex, vMvhd, aMvhd *memBox,
	vTrackIDs, aTrackNewIDs []uint32,
	aIDMap map[uint32]uint32,
	vHasFrags, aHasFrags bool,
) (memBox, error) {
	var (
		trexBoxes []memBox
		seenTrex  = make(map[uint32]bool)
		maxMehd   uint64
		hasMehd   bool
	)

	vTS, _, _ := readMvhdDuration(vMvhd.payload)
	var aTS uint32
	if aMvhd != nil {
		aTS, _, _ = readMvhdDuration(aMvhd.payload)
	}

	if vMvex != nil {
		kids, err := parseMemBoxes(vMvex.payload)
		if err != nil {
			return memBox{}, err
		}
		for _, k := range kids {
			switch k.typ {
			case "mehd":
				if dur, ok := readMehdDuration(k.payload); ok {
					hasMehd = true
					if dur > maxMehd {
						maxMehd = dur
					}
				}
			case "trex":
				if len(k.payload) >= 8 {
					tid := binary.BigEndian.Uint32(k.payload[4:8])
					seenTrex[tid] = true
					trexBoxes = append(trexBoxes, k)
				}
			}
		}
	}

	if aMvex != nil {
		kids, err := parseMemBoxes(aMvex.payload)
		if err != nil {
			return memBox{}, err
		}
		for _, k := range kids {
			switch k.typ {
			case "mehd":
				if dur, ok := readMehdDuration(k.payload); ok {
					hasMehd = true
					scaled := dur
					if aTS > 0 && vTS > 0 && aTS != vTS {
						scaled = uint64(float64(dur) * float64(vTS) / float64(aTS))
					}
					if scaled > maxMehd {
						maxMehd = scaled
					}
				}
			case "trex":
				if len(k.payload) >= 8 {
					p := make([]byte, len(k.payload))
					copy(p, k.payload)
					oldID := binary.BigEndian.Uint32(p[4:8])
					newID := oldID
					if mapped, ok := aIDMap[oldID]; ok {
						newID = mapped
					}
					binary.BigEndian.PutUint32(p[4:8], newID)
					seenTrex[newID] = true
					trexBoxes = append(trexBoxes, memBox{typ: "trex", payload: p})
				}
			}
		}
	}

	if vHasFrags {
		for _, id := range vTrackIDs {
			if !seenTrex[id] {
				seenTrex[id] = true
				trexBoxes = append(trexBoxes, defaultTrexBox(id))
			}
		}
	}
	if aHasFrags {
		for _, id := range aTrackNewIDs {
			if !seenTrex[id] {
				seenTrex[id] = true
				trexBoxes = append(trexBoxes, defaultTrexBox(id))
			}
		}
	}

	var mvexKids []memBox
	if hasMehd {
		if maxMehd <= math.MaxUint32 {
			p := make([]byte, 8)
			binary.BigEndian.PutUint32(p[4:8], uint32(maxMehd))
			mvexKids = append(mvexKids, memBox{typ: "mehd", payload: p})
		} else {
			p := make([]byte, 12)
			p[0] = 1
			binary.BigEndian.PutUint64(p[4:12], maxMehd)
			mvexKids = append(mvexKids, memBox{typ: "mehd", payload: p})
		}
	}
	mvexKids = append(mvexKids, trexBoxes...)
	return memBox{typ: "mvex", payload: encodeMemBoxes(mvexKids)}, nil
}

func extractMoofDecodeSec(
	moofPayload []byte,
	isAudio bool,
	aIDMap map[uint32]uint32,
	timescales map[uint32]uint32,
	fallback float64,
) float64 {
	kids, err := parseMemBoxes(moofPayload)
	if err != nil {
		return fallback
	}
	for _, k := range kids {
		if k.typ != "traf" {
			continue
		}
		trafKids, err := parseMemBoxes(k.payload)
		if err != nil {
			continue
		}
		var trackID uint32
		var hasTFDT bool
		var baseDecode uint64
		for _, tk := range trafKids {
			switch tk.typ {
			case "tfhd":
				if len(tk.payload) >= 8 {
					trackID = binary.BigEndian.Uint32(tk.payload[4:8])
				}
			case "tfdt":
				if len(tk.payload) >= 8 {
					if tk.payload[0] == 0 {
						baseDecode = uint64(binary.BigEndian.Uint32(tk.payload[4:8]))
						hasTFDT = true
					} else if tk.payload[0] == 1 && len(tk.payload) >= 12 {
						baseDecode = binary.BigEndian.Uint64(tk.payload[4:12])
						hasTFDT = true
					}
				}
			}
		}
		if hasTFDT {
			lookupID := trackID
			if isAudio {
				if mapped, ok := aIDMap[trackID]; ok {
					lookupID = mapped
				}
			}
			ts := timescales[lookupID]
			if ts > 0 {
				return float64(baseDecode) / float64(ts)
			}
		}
	}
	return fallback
}

func rewriteMoofPayload(
	moofPayload []byte,
	seqNum uint32,
	isAudio bool,
	aIDMap map[uint32]uint32,
	newMoofOffset int64,
	oldMoof, oldMdat mp4Box,
) ([]byte, error) {
	kids, err := parseMemBoxes(moofPayload)
	if err != nil {
		return nil, err
	}

	// Rewriting fixed-size uint32/uint64 fields preserves moof payload length.
	newMoofSize := int64(8 + len(moofPayload))
	mdatGap := oldMdat.offset - (oldMoof.offset + oldMoof.size)
	moofOffsetDelta := newMoofOffset - oldMoof.offset
	trunOffsetDelta := (newMoofSize - oldMoof.size) - mdatGap

	for i := range kids {
		switch kids[i].typ {
		case "mfhd":
			if len(kids[i].payload) >= 8 {
				p := make([]byte, len(kids[i].payload))
				copy(p, kids[i].payload)
				binary.BigEndian.PutUint32(p[4:8], seqNum)
				kids[i].payload = p
			}
		case "traf":
			trafKids, err := parseMemBoxes(kids[i].payload)
			if err != nil {
				return nil, err
			}
			needTrunShift := trunOffsetDelta != 0
			for j := range trafKids {
				if trafKids[j].typ != "tfhd" || len(trafKids[j].payload) < 8 {
					continue
				}
				p := make([]byte, len(trafKids[j].payload))
				copy(p, trafKids[j].payload)
				flags := uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3])
				if isAudio {
					oldID := binary.BigEndian.Uint32(p[4:8])
					if mapped, ok := aIDMap[oldID]; ok {
						binary.BigEndian.PutUint32(p[4:8], mapped)
					}
				}
				if (flags&0x000001) != 0 && len(p) >= 16 {
					// base-data-offset-present: shift absolute base offset to new location.
					oldBase := int64(binary.BigEndian.Uint64(p[8:16]))
					var newBase int64
					if oldBase >= oldMdat.offset {
						newBase = oldBase + moofOffsetDelta + trunOffsetDelta
						needTrunShift = false
					} else {
						newBase = oldBase + moofOffsetDelta
					}
					if newBase < 0 {
						newBase = 0
					}
					binary.BigEndian.PutUint64(p[8:16], uint64(newBase))
				}
				trafKids[j].payload = p
			}
			if needTrunShift {
				for j := range trafKids {
					if trafKids[j].typ != "trun" || len(trafKids[j].payload) < 12 {
						continue
					}
					p := make([]byte, len(trafKids[j].payload))
					copy(p, trafKids[j].payload)
					flags := uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3])
					if (flags & 0x000001) != 0 {
						orig := int32(binary.BigEndian.Uint32(p[8:12]))
						shifted := int32(int64(orig) + trunOffsetDelta)
						binary.BigEndian.PutUint32(p[8:12], uint32(shifted))
						trafKids[j].payload = p
					}
				}
			}
			kids[i].payload = encodeMemBoxes(trafKids)
		}
	}

	return encodeMemBoxes(kids), nil
}

func mdatHeaderSize(payloadSize int64) int64 {
	if payloadSize+8 > math.MaxUint32 {
		return 16
	}
	return 8
}

func writeMdatHeader(w io.Writer, payloadSize int64) error {
	if payloadSize+8 > math.MaxUint32 {
		var hdr [16]byte
		binary.BigEndian.PutUint32(hdr[0:4], 1)
		copy(hdr[4:8], "mdat")
		binary.BigEndian.PutUint64(hdr[8:16], uint64(payloadSize+16))
		_, err := w.Write(hdr[:])
		return err
	}
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(payloadSize+8))
	copy(hdr[4:8], "mdat")
	_, err := w.Write(hdr[:])
	return err
}

func readTrakID(trakPayload []byte) (uint32, bool) {
	children, err := parseMemBoxes(trakPayload)
	if err != nil {
		return 0, false
	}
	for _, b := range children {
		if b.typ != "tkhd" || len(b.payload) < 20 {
			continue
		}
		version := b.payload[0]
		if version == 0 && len(b.payload) >= 16 {
			return binary.BigEndian.Uint32(b.payload[12:16]), true
		}
		if version == 1 && len(b.payload) >= 24 {
			return binary.BigEndian.Uint32(b.payload[20:24]), true
		}
	}
	return 0, false
}

func setTrakID(trakPayload []byte, newID uint32) ([]byte, error) {
	children, err := parseMemBoxes(trakPayload)
	if err != nil {
		return nil, err
	}
	for i := range children {
		if children[i].typ != "tkhd" || len(children[i].payload) < 16 {
			continue
		}
		p := make([]byte, len(children[i].payload))
		copy(p, children[i].payload)
		version := p[0]
		if version == 0 && len(p) >= 16 {
			binary.BigEndian.PutUint32(p[12:16], newID)
		} else if version == 1 && len(p) >= 24 {
			binary.BigEndian.PutUint32(p[20:24], newID)
		}
		children[i].payload = p
	}
	return encodeMemBoxes(children), nil
}

func readMvhdDuration(payload []byte) (timescale uint32, duration uint64, ok bool) {
	if len(payload) < 20 {
		return 0, 0, false
	}
	version := payload[0]
	if version == 0 && len(payload) >= 20 {
		return binary.BigEndian.Uint32(payload[12:16]), uint64(binary.BigEndian.Uint32(payload[16:20])), true
	}
	if version == 1 && len(payload) >= 32 {
		return binary.BigEndian.Uint32(payload[20:24]), binary.BigEndian.Uint64(payload[24:32]), true
	}
	return 0, 0, false
}

func updateMvhd(vMvhd, aMvhd *memBox, nextTrackID uint32) error {
	p := make([]byte, len(vMvhd.payload))
	copy(p, vMvhd.payload)
	if len(p) < 100 {
		return ErrUnsupportedLayout
	}
	version := p[0]
	vTS, vDur, ok := readMvhdDuration(p)
	if ok && aMvhd != nil {
		if aTS, aDur, aok := readMvhdDuration(aMvhd.payload); aok && aTS > 0 && vTS > 0 {
			scaledA := uint64(float64(aDur) * float64(vTS) / float64(aTS))
			if scaledA > vDur {
				if version == 0 && scaledA <= math.MaxUint32 {
					binary.BigEndian.PutUint32(p[16:20], uint32(scaledA))
				} else if version == 1 {
					binary.BigEndian.PutUint64(p[24:32], scaledA)
				}
			}
		}
	}
	// next_track_ID is the final 4 bytes of mvhd.
	binary.BigEndian.PutUint32(p[len(p)-4:], nextTrackID)
	vMvhd.payload = p
	return nil
}

func shiftTrakOffsets(payload []byte, delta int64, forceCo64 bool) ([]byte, bool, error) {
	children, err := parseMemBoxes(payload)
	if err != nil {
		return nil, false, err
	}
	overflow := false
	for i := range children {
		switch children[i].typ {
		case "mdia", "minf", "stbl":
			updated, ov, err := shiftTrakOffsets(children[i].payload, delta, forceCo64)
			if err != nil {
				return nil, false, err
			}
			if ov {
				overflow = true
			}
			children[i].payload = updated
		case "stco":
			if len(children[i].payload) < 8 {
				return nil, false, errors.New("truncated stco box")
			}
			count := int(binary.BigEndian.Uint32(children[i].payload[4:8]))
			if 8+count*4 > len(children[i].payload) {
				return nil, false, errors.New("corrupt stco entry count")
			}
			if forceCo64 {
				co64 := make([]byte, 8+count*8)
				copy(co64[0:8], children[i].payload[0:8])
				for j := 0; j < count; j++ {
					orig := int64(binary.BigEndian.Uint32(children[i].payload[8+j*4 : 12+j*4]))
					shifted := orig + delta
					if shifted < 0 {
						shifted = 0
					}
					binary.BigEndian.PutUint64(co64[8+j*8:16+j*8], uint64(shifted))
				}
				children[i].typ = "co64"
				children[i].payload = co64
			} else {
				stco := make([]byte, len(children[i].payload))
				copy(stco, children[i].payload)
				for j := 0; j < count; j++ {
					orig := int64(binary.BigEndian.Uint32(stco[8+j*4 : 12+j*4]))
					shifted := orig + delta
					if shifted < 0 {
						shifted = 0
					}
					if shifted > math.MaxUint32 {
						overflow = true
						continue
					}
					binary.BigEndian.PutUint32(stco[8+j*4:12+j*4], uint32(shifted))
				}
				children[i].payload = stco
			}
		case "co64":
			if len(children[i].payload) < 8 {
				return nil, false, errors.New("truncated co64 box")
			}
			count := int(binary.BigEndian.Uint32(children[i].payload[4:8]))
			if 8+count*8 > len(children[i].payload) {
				return nil, false, errors.New("corrupt co64 entry count")
			}
			co64 := make([]byte, len(children[i].payload))
			copy(co64, children[i].payload)
			for j := 0; j < count; j++ {
				orig := int64(binary.BigEndian.Uint64(co64[8+j*8 : 16+j*8]))
				shifted := orig + delta
				if shifted < 0 {
					shifted = 0
				}
				binary.BigEndian.PutUint64(co64[8+j*8:16+j*8], uint64(shifted))
			}
			children[i].payload = co64
		}
	}
	return encodeMemBoxes(children), overflow, nil
}

// ---------------------------------------------------------------------------
// Pure-Go WebM (EBML / Matroska) Track Merger
// ---------------------------------------------------------------------------

const (
	ebmlIDHeader         = 0x1A45DFA3
	ebmlIDSegment        = 0x18538067
	ebmlIDInfo           = 0x1549A966
	ebmlIDTimestampScale = 0x2AD7B1
	ebmlIDDuration       = 0x4489
	ebmlIDMuxingApp      = 0x4D80
	ebmlIDWritingApp     = 0x5741
	ebmlIDTracks         = 0x1654AE6B
	ebmlIDTrackEntry     = 0xAE
	ebmlIDTrackNumber    = 0xD7
	ebmlIDCluster        = 0x1F43B675
	ebmlIDClusterTime    = 0xE7
	ebmlIDSimpleBlock    = 0xA3
	ebmlIDBlockGroup     = 0xA0
	ebmlIDBlock          = 0xA1
	ebmlIDBlockDuration  = 0x9B
)

type ebmlElement struct {
	id      uint64
	payload []byte
}

type webmBlock struct {
	absNS     int64
	trackNum  uint64
	isKey     bool
	simple    bool
	blockData []byte // payload of SimpleBlock or Block AFTER the track number VINT
	extraGrp  []ebmlElement
}

type parsedWebM struct {
	timestampScale uint64
	durationNS     float64
	trackEntry     []byte
	blocks         []webmBlock
}

// RemuxWebM merges a WebM video file and a WebM audio file into outputPath in pure Go.
func RemuxWebM(videoPath, audioPath, outputPath string) error {
	vData, err := os.ReadFile(videoPath)
	if err != nil {
		return err
	}
	aData, err := os.ReadFile(audioPath)
	if err != nil {
		return err
	}

	vp, err := parseWebMFile(vData, 1)
	if err != nil {
		return fmt.Errorf("parse video webm: %w", err)
	}
	ap, err := parseWebMFile(aData, 2)
	if err != nil {
		return fmt.Errorf("parse audio webm: %w", err)
	}

	vTrack, err := rewriteWebMTrackNumber(vp.trackEntry, 1)
	if err != nil {
		return err
	}
	aTrack, err := rewriteWebMTrackNumber(ap.trackEntry, 2)
	if err != nil {
		return err
	}

	// Merge blocks in ascending timestamp order (vp.blocks and ap.blocks are already sorted per track).
	merged := make([]webmBlock, 0, len(vp.blocks)+len(ap.blocks))
	i, j := 0, 0
	for i < len(vp.blocks) && j < len(ap.blocks) {
		if vp.blocks[i].absNS <= ap.blocks[j].absNS {
			merged = append(merged, vp.blocks[i])
			i++
		} else {
			merged = append(merged, ap.blocks[j])
			j++
		}
	}
	merged = append(merged, vp.blocks[i:]...)
	merged = append(merged, ap.blocks[j:]...)

	const outScale = uint64(1_000_000) // 1 ms ticks
	durNS := vp.durationNS
	if ap.durationNS > durNS {
		durNS = ap.durationNS
	}
	if len(merged) > 0 {
		lastNS := float64(merged[len(merged)-1].absNS)
		if lastNS > durNS {
			durNS = lastNS
		}
	}

	var segBuf bytes.Buffer
	// Info element
	var infoBuf bytes.Buffer
	writeEBMLElement(&infoBuf, ebmlIDTimestampScale, encodeEBMLUint(outScale))
	if durNS > 0 {
		var f64 [8]byte
		binary.BigEndian.PutUint64(f64[:], math.Float64bits(durNS/float64(outScale)))
		writeEBMLElement(&infoBuf, ebmlIDDuration, f64[:])
	}
	writeEBMLElement(&infoBuf, ebmlIDMuxingApp, []byte("gdl"))
	writeEBMLElement(&infoBuf, ebmlIDWritingApp, []byte("gdl"))
	writeEBMLElement(&segBuf, ebmlIDInfo, infoBuf.Bytes())

	// Tracks element
	var tracksBuf bytes.Buffer
	writeEBMLElement(&tracksBuf, ebmlIDTrackEntry, vTrack)
	writeEBMLElement(&tracksBuf, ebmlIDTrackEntry, aTrack)
	writeEBMLElement(&segBuf, ebmlIDTracks, tracksBuf.Bytes())

	// Clusters
	var clusterBuf bytes.Buffer
	clusterStartMS := int64(-1)
	flushCluster := func() {
		if clusterBuf.Len() == 0 {
			return
		}
		writeEBMLElement(&segBuf, ebmlIDCluster, clusterBuf.Bytes())
		clusterBuf.Reset()
	}

	for _, blk := range merged {
		tsMS := blk.absNS / int64(outScale)
		needNew := clusterStartMS < 0 ||
			tsMS-clusterStartMS > 30000 ||
			tsMS < clusterStartMS ||
			(blk.trackNum == 1 && blk.isKey && tsMS-clusterStartMS >= 2000)
		if needNew {
			flushCluster()
			clusterStartMS = tsMS
			if clusterStartMS < 0 {
				clusterStartMS = 0
			}
			writeEBMLElement(&clusterBuf, ebmlIDClusterTime, encodeEBMLUint(uint64(clusterStartMS)))
		}
		rel := tsMS - clusterStartMS
		if rel < -32768 || rel > 32767 {
			flushCluster()
			clusterStartMS = tsMS
			if clusterStartMS < 0 {
				clusterStartMS = 0
			}
			writeEBMLElement(&clusterBuf, ebmlIDClusterTime, encodeEBMLUint(uint64(clusterStartMS)))
			rel = 0
		}

		// Rebuild block payload with new TrackNumber VINT + int16 relative timestamp + flags/frame.
		rawBlock := make([]byte, 1+len(blk.blockData))
		rawBlock[0] = byte(0x80 | blk.trackNum) // VINT for track 1 or 2
		copy(rawBlock[1:], blk.blockData)
		binary.BigEndian.PutUint16(rawBlock[1:3], uint16(int16(rel)))

		if blk.simple {
			writeEBMLElement(&clusterBuf, ebmlIDSimpleBlock, rawBlock)
		} else {
			var grpBuf bytes.Buffer
			writeEBMLElement(&grpBuf, ebmlIDBlock, rawBlock)
			for _, extra := range blk.extraGrp {
				writeEBMLElement(&grpBuf, extra.id, extra.payload)
			}
			writeEBMLElement(&clusterBuf, ebmlIDBlockGroup, grpBuf.Bytes())
		}
	}
	flushCluster()

	out, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer out.Close()

	// Standard WebM EBML header.
	var ebmlHdr bytes.Buffer
	writeEBMLElement(&ebmlHdr, 0x4286, []byte{1})          // EBMLVersion
	writeEBMLElement(&ebmlHdr, 0x42F7, []byte{1})          // EBMLReadVersion
	writeEBMLElement(&ebmlHdr, 0x42F2, []byte{4})          // EBMLMaxIDLength
	writeEBMLElement(&ebmlHdr, 0x42F3, []byte{8})          // EBMLMaxSizeLength
	writeEBMLElement(&ebmlHdr, 0x4282, []byte("webm"))     // DocType
	writeEBMLElement(&ebmlHdr, 0x4287, []byte{4})          // DocTypeVersion
	writeEBMLElement(&ebmlHdr, 0x4285, []byte{2})          // DocTypeReadVersion

	var fullHdr bytes.Buffer
	writeEBMLElement(&fullHdr, ebmlIDHeader, ebmlHdr.Bytes())
	if _, err := out.Write(fullHdr.Bytes()); err != nil {
		return err
	}

	var segOut bytes.Buffer
	writeEBMLElement(&segOut, ebmlIDSegment, segBuf.Bytes())
	if _, err := out.Write(segOut.Bytes()); err != nil {
		return err
	}
	return out.Sync()
}

func parseWebMFile(data []byte, targetTrack uint64) (*parsedWebM, error) {
	elems, err := parseEBMLElements(data)
	if err != nil {
		return nil, err
	}
	var segPayload []byte
	for _, el := range elems {
		if el.id == ebmlIDSegment {
			segPayload = el.payload
			break
		}
	}
	if len(segPayload) == 0 {
		return nil, ErrUnsupportedLayout
	}

	segElems, err := parseEBMLElements(segPayload)
	if err != nil {
		return nil, err
	}

	res := &parsedWebM{timestampScale: 1_000_000}
	var rawDuration float64
	for _, el := range segElems {
		switch el.id {
		case ebmlIDInfo:
			infoElems, err := parseEBMLElements(el.payload)
			if err != nil {
				return nil, err
			}
			for _, ie := range infoElems {
				switch ie.id {
				case ebmlIDTimestampScale:
					if v := decodeEBMLUint(ie.payload); v > 0 {
						res.timestampScale = v
					}
				case ebmlIDDuration:
					rawDuration = decodeEBMLFloat(ie.payload)
				}
			}
		case ebmlIDTracks:
			trackElems, err := parseEBMLElements(el.payload)
			if err != nil {
				return nil, err
			}
			for _, te := range trackElems {
				if te.id == ebmlIDTrackEntry && len(res.trackEntry) == 0 {
					res.trackEntry = te.payload
				}
			}
		case ebmlIDCluster:
			cElems, err := parseEBMLElements(el.payload)
			if err != nil {
				return nil, err
			}
			var clusterTS int64
			for _, ce := range cElems {
				switch ce.id {
				case ebmlIDClusterTime:
					clusterTS = int64(decodeEBMLUint(ce.payload))
				case ebmlIDSimpleBlock:
					_, consumed, ok := readEBMLVintVal(ce.payload)
					if !ok || consumed+3 > len(ce.payload) {
						continue
					}
					rest := ce.payload[consumed:]
					relTS := int64(int16(binary.BigEndian.Uint16(rest[0:2])))
					flags := rest[2]
					res.blocks = append(res.blocks, webmBlock{
						absNS:     (clusterTS + relTS) * int64(res.timestampScale),
						trackNum:  targetTrack,
						isKey:     (flags & 0x80) != 0,
						simple:    true,
						blockData: rest,
					})
				case ebmlIDBlockGroup:
					gElems, err := parseEBMLElements(ce.payload)
					if err != nil {
						continue
					}
					var blkBytes []byte
					var extras []ebmlElement
					for _, ge := range gElems {
						if ge.id == ebmlIDBlock {
							blkBytes = ge.payload
						} else if ge.id == ebmlIDBlockDuration {
							extras = append(extras, ge)
						}
					}
					if len(blkBytes) == 0 {
						continue
					}
					_, consumed, ok := readEBMLVintVal(blkBytes)
					if !ok || consumed+3 > len(blkBytes) {
						continue
					}
					rest := blkBytes[consumed:]
					relTS := int64(int16(binary.BigEndian.Uint16(rest[0:2])))
					res.blocks = append(res.blocks, webmBlock{
						absNS:     (clusterTS + relTS) * int64(res.timestampScale),
						trackNum:  targetTrack,
						isKey:     false,
						simple:    false,
						blockData: rest,
						extraGrp:  extras,
					})
				}
			}
		}
	}

	if len(res.trackEntry) == 0 || len(res.blocks) == 0 {
		return nil, ErrUnsupportedLayout
	}
	res.durationNS = rawDuration * float64(res.timestampScale)
	return res, nil
}

func rewriteWebMTrackNumber(trackEntry []byte, newNum uint64) ([]byte, error) {
	elems, err := parseEBMLElements(trackEntry)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	replaced := false
	for _, el := range elems {
		if el.id == ebmlIDTrackNumber {
			writeEBMLElement(&buf, ebmlIDTrackNumber, encodeEBMLUint(newNum))
			replaced = true
		} else {
			writeEBMLElement(&buf, el.id, el.payload)
		}
	}
	if !replaced {
		writeEBMLElement(&buf, ebmlIDTrackNumber, encodeEBMLUint(newNum))
	}
	return buf.Bytes(), nil
}

func parseEBMLElements(data []byte) ([]ebmlElement, error) {
	var out []ebmlElement
	pos := 0
	for pos < len(data) {
		id, idLen, ok := readEBMLID(data[pos:])
		if !ok {
			return nil, ErrUnsupportedLayout
		}
		pos += idLen
		sz, szLen, unknownSize, ok := readEBMLSize(data[pos:])
		if !ok {
			return nil, ErrUnsupportedLayout
		}
		pos += szLen
		if unknownSize {
			// Unknown-size Segment or Cluster extends to end of buffer.
			out = append(out, ebmlElement{id: id, payload: data[pos:]})
			break
		}
		if pos+int(sz) > len(data) {
			return nil, ErrUnsupportedLayout
		}
		out = append(out, ebmlElement{id: id, payload: data[pos : pos+int(sz)]})
		pos += int(sz)
	}
	return out, nil
}

func readEBMLID(b []byte) (uint64, int, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	mask := byte(0x80)
	length := 1
	for (b[0] & mask) == 0 {
		mask >>= 1
		length++
		if length > 4 {
			return 0, 0, false
		}
	}
	if length > len(b) {
		return 0, 0, false
	}
	var val uint64
	for i := 0; i < length; i++ {
		val = (val << 8) | uint64(b[i])
	}
	return val, length, true
}

func readEBMLSize(b []byte) (uint64, int, bool, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false, false
	}
	mask := byte(0x80)
	length := 1
	for (b[0] & mask) == 0 {
		mask >>= 1
		length++
		if length > 8 {
			return 0, 0, false, false
		}
	}
	if length > len(b) {
		return 0, 0, false, false
	}
	val := uint64(b[0] & (mask - 1))
	allOnes := (b[0] & (mask - 1)) == (mask - 1)
	for i := 1; i < length; i++ {
		val = (val << 8) | uint64(b[i])
		if b[i] != 0xFF {
			allOnes = false
		}
	}
	return val, length, allOnes, true
}

func readEBMLVintVal(b []byte) (uint64, int, bool) {
	v, n, _, ok := readEBMLSize(b)
	return v, n, ok
}

func writeEBMLElement(buf *bytes.Buffer, id uint64, payload []byte) {
	writeEBMLID(buf, id)
	writeEBMLSize(buf, uint64(len(payload)))
	buf.Write(payload)
}

func writeEBMLID(buf *bytes.Buffer, id uint64) {
	switch {
	case id <= 0xFF:
		buf.WriteByte(byte(id))
	case id <= 0xFFFF:
		buf.Write([]byte{byte(id >> 8), byte(id)})
	case id <= 0xFFFFFF:
		buf.Write([]byte{byte(id >> 16), byte(id >> 8), byte(id)})
	default:
		buf.Write([]byte{byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)})
	}
}

func writeEBMLSize(buf *bytes.Buffer, sz uint64) {
	switch {
	case sz < (1<<7)-1:
		buf.WriteByte(byte(0x80 | sz))
	case sz < (1<<14)-1:
		buf.Write([]byte{byte(0x40 | (sz >> 8)), byte(sz)})
	case sz < (1<<21)-1:
		buf.Write([]byte{byte(0x20 | (sz >> 16)), byte(sz >> 8), byte(sz)})
	case sz < (1<<28)-1:
		buf.Write([]byte{byte(0x10 | (sz >> 24)), byte(sz >> 16), byte(sz >> 8), byte(sz)})
	default:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], sz)
		b[0] |= 0x01
		buf.Write(b[:])
	}
}

func encodeEBMLUint(v uint64) []byte {
	if v == 0 {
		return []byte{0}
	}
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	i := 0
	for i < 7 && b[i] == 0 {
		i++
	}
	return b[i:]
}

func decodeEBMLUint(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = (v << 8) | uint64(c)
	}
	return v
}

func decodeEBMLFloat(b []byte) float64 {
	switch len(b) {
	case 4:
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b)))
	case 8:
		return math.Float64frombits(binary.BigEndian.Uint64(b))
	default:
		return 0
	}
}

//go:build ignore

// Pure-Go generator for Windows amd64 PECOFF .syso containing Tide Node's multi-size icon resource.
// Run via: go run scripts/gen_icon_syso.go
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func renderIconPNG(size int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg := color.NRGBA{R: 15, G: 23, B: 42, A: 255}
	accent := color.NRGBA{R: 16, G: 185, B: 129, A: 255}
	fg := color.NRGBA{R: 255, G: 255, B: 255, A: 255}

	fs := float64(size)
	r := fs * 0.22
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x), float64(y)
			inside := true
			switch {
			case fx < r && fy < r:
				inside = math.Hypot(fx-r, fy-r) <= r
			case fx > fs-1-r && fy < r:
				inside = math.Hypot(fx-(fs-1-r), fy-r) <= r
			case fx < r && fy > fs-1-r:
				inside = math.Hypot(fx-r, fy-(fs-1-r)) <= r
			case fx > fs-1-r && fy > fs-1-r:
				inside = math.Hypot(fx-(fs-1-r), fy-(fs-1-r)) <= r
			}
			if inside {
				img.SetNRGBA(x, y, bg)
			}
		}
	}

	xMin := int(math.Round(fs * 0.20))
	xMax := int(math.Round(fs * 0.79))
	thick := max(1, int(math.Round(fs*0.036)))
	for _, yRatio := range []float64{0.40, 0.62} {
		yOff := fs * yRatio
		amp := fs * 0.08
		for x := xMin; x <= xMax; x++ {
			t := float64(x-xMin) / float64(max(1, xMax-xMin)) * 2.0 * math.Pi
			wy := int(math.Round(yOff + amp*math.Sin(t)))
			for dy := -thick; dy <= thick; dy++ {
				if wy+dy >= 2 && wy+dy < size-2 {
					img.SetNRGBA(x, wy+dy, fg)
				}
			}
		}
	}

	dotX, dotY, dotR := fs*0.77, fs*0.23, fs*0.075
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if math.Hypot(float64(x)-dotX, float64(y)-dotY) <= dotR {
				img.SetNRGBA(x, y, accent)
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// buildRsrcSection constructs a minimal valid Windows .rsrc section containing
// RT_ICON (type 3) entries and RT_GROUP_ICON (type 14, id 1) plus COFF relocations.
func buildRsrcSection(sizes []int, pngs [][]byte) ([]byte, []uint32) {
	// Resource tree:
	// Level 0 (root): 2 ID entries -> type 3 (RT_ICON), type 14 (RT_GROUP_ICON)
	// Level 1 (type 3): N ID entries -> IDs 1..N
	// Level 1 (type 14): 1 ID entry -> ID 1
	// Level 2 (lang 0x0409): 1 entry each for N icons + 1 group icon
	// Data entries: N + 1 IMAGE_RESOURCE_DATA_ENTRY (16 bytes each)
	// Raw payloads: group icon header+entries, then N PNG blobs

	n := len(sizes)
	dirSize := func(entries int) uint32 { return uint32(16 + entries*8) }

	offRoot := uint32(0)
	offType3 := offRoot + dirSize(2)
	offType14 := offType3 + dirSize(n)

	offIconLangs := make([]uint32, n)
	cur := offType14 + dirSize(1)
	for i := 0; i < n; i++ {
		offIconLangs[i] = cur
		cur += dirSize(1)
	}
	offGroupLang := cur
	cur += dirSize(1)

	offIconDataEntries := make([]uint32, n)
	for i := 0; i < n; i++ {
		offIconDataEntries[i] = cur
		cur += 16
	}
	offGroupDataEntry := cur
	cur += 16

	// Align payloads to 4 bytes
	align4 := func(v uint32) uint32 { return (v + 3) &^ 3 }
	cur = align4(cur)

	// Build GRPICONDIR payload
	var grpBuf bytes.Buffer
	_ = binary.Write(&grpBuf, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&grpBuf, binary.LittleEndian, uint16(1)) // type = ICON
	_ = binary.Write(&grpBuf, binary.LittleEndian, uint16(n)) // count
	for i, sz := range sizes {
		w := byte(sz)
		if sz >= 256 {
			w = 0
		}
		_ = grpBuf.WriteByte(w)                                            // bWidth
		_ = grpBuf.WriteByte(w)                                            // bHeight
		_ = grpBuf.WriteByte(0)                                            // bColorCount
		_ = grpBuf.WriteByte(0)                                            // bReserved
		_ = binary.Write(&grpBuf, binary.LittleEndian, uint16(1))          // wPlanes
		_ = binary.Write(&grpBuf, binary.LittleEndian, uint16(32))         // wBitCount
		_ = binary.Write(&grpBuf, binary.LittleEndian, uint32(len(pngs[i])))
		_ = binary.Write(&grpBuf, binary.LittleEndian, uint16(i+1))        // nID
	}
	grpBytes := grpBuf.Bytes()

	offGroupPayload := cur
	cur = align4(cur + uint32(len(grpBytes)))

	offIconPayloads := make([]uint32, n)
	for i := 0; i < n; i++ {
		offIconPayloads[i] = cur
		cur = align4(cur + uint32(len(pngs[i])))
	}
	totalSize := cur

	sec := make([]byte, totalSize)
	putDir := func(off uint32, idCount uint16) {
		binary.LittleEndian.PutUint16(sec[off+14:], idCount)
	}
	putEntry := func(off uint32, id uint32, target uint32, isSubdir bool) {
		binary.LittleEndian.PutUint32(sec[off:], id)
		val := target
		if isSubdir {
			val |= 0x80000000
		}
		binary.LittleEndian.PutUint32(sec[off+4:], val)
	}

	// Root dir
	putDir(offRoot, 2)
	putEntry(offRoot+16, 3, offType3, true)   // RT_ICON
	putEntry(offRoot+24, 14, offType14, true) // RT_GROUP_ICON

	// Type 3 dir (icons 1..N)
	putDir(offType3, uint16(n))
	for i := 0; i < n; i++ {
		putEntry(offType3+16+uint32(i*8), uint32(i+1), offIconLangs[i], true)
	}

	// Type 14 dir (group icon 1)
	putDir(offType14, 1)
	putEntry(offType14+16, 1, offGroupLang, true)

	// Lang dirs (0x0409 en-US)
	for i := 0; i < n; i++ {
		putDir(offIconLangs[i], 1)
		putEntry(offIconLangs[i]+16, 0x0409, offIconDataEntries[i], false)
	}
	putDir(offGroupLang, 1)
	putEntry(offGroupLang+16, 0x0409, offGroupDataEntry, false)

	// Data entries + record relocation offsets (first uint32 of each IMAGE_RESOURCE_DATA_ENTRY is an RVA!)
	var relocOffsets []uint32
	for i := 0; i < n; i++ {
		eOff := offIconDataEntries[i]
		binary.LittleEndian.PutUint32(sec[eOff:], offIconPayloads[i])
		binary.LittleEndian.PutUint32(sec[eOff+4:], uint32(len(pngs[i])))
		relocOffsets = append(relocOffsets, eOff)
	}
	binary.LittleEndian.PutUint32(sec[offGroupDataEntry:], offGroupPayload)
	binary.LittleEndian.PutUint32(sec[offGroupDataEntry+4:], uint32(len(grpBytes)))
	relocOffsets = append(relocOffsets, offGroupDataEntry)

	// Copy payloads
	copy(sec[offGroupPayload:], grpBytes)
	for i := 0; i < n; i++ {
		copy(sec[offIconPayloads[i]:], pngs[i])
	}

	return sec, relocOffsets
}

func writeCOFFSyso(outPath string, rsrc []byte, relocOffsets []uint32) error {
	// PECOFF amd64 object file:
	// - COFF File Header (20 bytes)
	// - 1 Section Header ".rsrc" (40 bytes)
	// - Raw .rsrc section data
	// - Relocation table (10 bytes * len(relocOffsets)), Type = IMAGE_REL_AMD64_ADDR32NB (3)
	// - Symbol table (1 symbol ".rsrc", 18 bytes)
	// - String table size (4 bytes = 4)
	const (
		machineAMD64       = 0x8664
		relAMD64Addr32NB   = 0x0003
		scnCntInitData     = 0x00000040
		scnMemRead         = 0x40000000
		headerSize         = 20
		secHeaderSize      = 40
	)

	ptrRawData := uint32(headerSize + secHeaderSize)
	ptrRelocs := ptrRawData + uint32(len(rsrc))
	ptrSymbols := ptrRelocs + uint32(len(relocOffsets)*10)

	var buf bytes.Buffer
	// COFF File Header
	_ = binary.Write(&buf, binary.LittleEndian, uint16(machineAMD64))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // NumberOfSections
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // TimeDateStamp
	_ = binary.Write(&buf, binary.LittleEndian, ptrSymbols)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1)) // NumberOfSymbols
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // SizeOfOptionalHeader
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // Characteristics

	// Section Header ".rsrc"
	var secName [8]byte
	copy(secName[:], ".rsrc")
	buf.Write(secName[:])
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))                 // VirtualSize
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))                 // VirtualAddress
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(rsrc)))         // SizeOfRawData
	_ = binary.Write(&buf, binary.LittleEndian, ptrRawData)                // PointerToRawData
	_ = binary.Write(&buf, binary.LittleEndian, ptrRelocs)                 // PointerToRelocations
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))                 // PointerToLinenumbers
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(relocOffsets))) // NumberOfRelocations
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))                 // NumberOfLinenumbers
	_ = binary.Write(&buf, binary.LittleEndian, uint32(scnCntInitData|scnMemRead))

	// Section Raw Data
	buf.Write(rsrc)

	// Relocations referencing symbol index 0 (".rsrc")
	for _, rOff := range relocOffsets {
		_ = binary.Write(&buf, binary.LittleEndian, rOff)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(relAMD64Addr32NB))
	}

	// Symbol Table: 1 section symbol ".rsrc"
	buf.Write(secName[:])
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&buf, binary.LittleEndian, int16(1))  // SectionNumber = 1
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // Type
	_ = binary.Write(&buf, binary.LittleEndian, uint8(3))  // IMAGE_SYM_CLASS_STATIC
	_ = binary.Write(&buf, binary.LittleEndian, uint8(0))  // NumberOfAuxSymbols

	// Empty String Table (4 bytes length field)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4))

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, buf.Bytes(), 0o644)
}

func main() {
	sizes := []int{16, 32, 48, 64, 128}
	pngs := make([][]byte, len(sizes))
	for i, sz := range sizes {
		pngs[i] = renderIconPNG(sz)
	}
	rsrc, relocs := buildRsrcSection(sizes, pngs)
	out := filepath.Join("cmd", "app", "tide_node_windows_amd64.syso")
	if err := writeCOFFSyso(out, rsrc, relocs); err != nil {
		panic(err)
	}
	fmt.Printf("Generated %s (%d bytes, %d icon sizes)\n", out, len(rsrc), len(sizes))
}

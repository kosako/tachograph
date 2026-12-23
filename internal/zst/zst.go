// Package zst reads Zstandard files with the standard library alone. Go has a
// decoder but exports none (golang/go#62513), save through debug/elf, which
// reads compressed debug sections with it: so the file is presented as the one
// compressed section of an ELF file, whose headers are made up here (#583).
// Once the standard library exports a decoder, this package is where to put it.
package zst

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"io"
)

// NewReader returns a reader of what the Zstandard file r, of size bytes,
// holds. A file that is damaged or cut short fails while it is read, after
// what came before the damage, and so does an empty one.
func NewReader(r io.ReaderAt, size int64) (io.Reader, error) {
	// The ELF file: its header, the three section headers (the empty first one
	// that ELF asks for, the section names, the compressed section), the names,
	// and the compressed section, which is a header of its own and then r.
	const (
		ehdr, shdr, chdr = 64, 64, 24 // the sizes of the 64-bit structures
		names            = "\x00.names\x00.zst\x00\x00\x00\x00"
		namesAt          = ehdr + 3*shdr
		sectionAt        = namesAt + len(names)
	)
	var head bytes.Buffer
	put := func(v any) { _ = binary.Write(&head, binary.LittleEndian, v) } // a Buffer takes everything
	h := elf.Header64{
		Type: uint16(elf.ET_REL), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT),
		Shoff: ehdr, Ehsize: ehdr, Shentsize: shdr, Shnum: 3, Shstrndx: 1,
	}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS] = byte(elf.ELFCLASS64)
	h.Ident[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	h.Ident[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	put(h)
	put(elf.Section64{})
	put(elf.Section64{Name: 1, Type: uint32(elf.SHT_STRTAB), Off: namesAt, Size: uint64(len(names))})
	put(elf.Section64{Name: 8, Type: uint32(elf.SHT_PROGBITS), Flags: uint64(elf.SHF_COMPRESSED), Off: uint64(sectionAt), Size: uint64(chdr + size)})
	head.WriteString(names)
	put(elf.Chdr64{Type: uint32(elf.COMPRESS_ZSTD), Addralign: 1})

	f, err := elf.NewFile(&prefixed{head: head.Bytes(), r: r})
	if err != nil {
		return nil, err
	}
	return f.Section(".zst").Open(), nil
}

// prefixed is r with head before it.
type prefixed struct {
	head []byte
	r    io.ReaderAt
}

func (p *prefixed) ReadAt(b []byte, off int64) (n int, err error) {
	if off < int64(len(p.head)) {
		if n = copy(b, p.head[off:]); n == len(b) {
			return n, nil
		}
		b, off = b[n:], int64(len(p.head))
	}
	m, err := p.r.ReadAt(b, off-int64(len(p.head)))
	return n + m, err
}

// Command release checks that a signed program of a release is the program
// its tag builds, with nothing added but a code signature.
//
//	go run ./release SIGNED BUILT
//
// It takes the signature off SIGNED, as below, and wants what is left equal
// to BUILT byte for byte, but for zero bytes at the end, which signers add
// to align what they append.
//
// An Authenticode signature on a Windows program sets the checksum of the
// optional header, points the security entry of the data directory at a
// certificate table, and appends that table. The check sets those two
// fields to zero and cuts the table off. The table must start past every
// section and run to the end of the file, so nothing is hidden in or after
// it.
//
// Apple's codesign on a macOS program adds or reuses an LC_CODE_SIGNATURE
// load command, the last one, and puts its data at the end of the file,
// which is the end of the __LINKEDIT segment. It changes the count and size
// of the load commands and the sizes of __LINKEDIT, and may pad the string
// table. The check takes that command out, sets those sizes to zero, and
// cuts the data off. The data must start past the string table and run to
// the end of the file. Go's linker signs an arm64 program itself, so the
// build loses its own signature the same way.
//
// This proves that SIGNED is BUILT with signature data added. It does not
// prove whose signature that is. The release workflow checks that before
// it publishes, and Windows and macOS check it when the program runs.
package main

import (
	"bytes"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go run ./release SIGNED BUILT")
		os.Exit(2)
	}
	signed, err := os.ReadFile(os.Args[1])
	if err == nil {
		var built []byte
		if built, err = os.ReadFile(os.Args[2]); err == nil {
			err = same(signed, built)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

// same returns nil if signed is built with a signature added. It changes
// both.
func same(signed, built []byte) error {
	unsign := unsignPE
	if bytes.HasPrefix(built, []byte{0xcf, 0xfa, 0xed, 0xfe}) {
		unsign = unsignMachO
	}
	s, ok, err := unsign(signed)
	if err == nil && !ok {
		err = errors.New("it has no signature")
	}
	if err != nil {
		return err
	}
	b, _, err := unsign(built)
	if err != nil {
		return fmt.Errorf("the build: %v", err)
	}
	if !bytes.Equal(bytes.TrimRight(s, "\x00"), bytes.TrimRight(b, "\x00")) {
		return errors.New("it differs from the build under its signature")
	}
	return nil
}

// unsignPE takes the Authenticode signature off a Windows program, and
// says whether it had one.
func unsignPE(b []byte) ([]byte, bool, error) {
	f, err := pe.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, false, err
	}
	// The optional header follows the PE signature and the file header,
	// and its data directory starts 96 bytes in, or 112 in a PE32+.
	opt := int(binary.LittleEndian.Uint32(b[0x3c:])) + 4 + 20
	var dir pe.DataDirectory
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		dir = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
		clear(b[opt+96+8*pe.IMAGE_DIRECTORY_ENTRY_SECURITY:][:8])
	case *pe.OptionalHeader64:
		dir = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
		clear(b[opt+112+8*pe.IMAGE_DIRECTORY_ENTRY_SECURITY:][:8])
	default:
		return nil, false, errors.New("it has no optional header")
	}
	clear(b[opt+64:][:4])
	if dir.Size == 0 {
		return b, false, nil
	}
	at := int64(dir.VirtualAddress)
	if at+int64(dir.Size) != int64(len(b)) {
		return nil, false, errors.New("its certificate table does not run to the end of the file")
	}
	for _, s := range f.Sections {
		if at < int64(s.Offset)+int64(s.Size) {
			return nil, false, errors.New("its certificate table starts inside the program")
		}
	}
	return b[:at], true, nil
}

// unsignMachO takes the code signature off a 64-bit macOS program, and says
// whether it had one.
func unsignMachO(b []byte) ([]byte, bool, error) {
	f, err := macho.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, false, err
	}
	le := binary.LittleEndian
	if f.Magic != macho.Magic64 || f.ByteOrder != le {
		return nil, false, errors.New("it is not a 64-bit macOS program")
	}
	// The load commands follow the 32 bytes of the header. NewFile has
	// checked that their sizes add up.
	sig, linkedit, strEnd := 0, 0, int64(0)
	for i, off := uint32(0), 32; i < f.Ncmd; i, off = i+1, off+int(le.Uint32(b[off+4:])) {
		switch cmd := macho.LoadCmd(le.Uint32(b[off:])); {
		case cmd == 0x1d: // LC_CODE_SIGNATURE
			if i != f.Ncmd-1 {
				return nil, false, errors.New("its signature is not the last load command")
			}
			sig = off
		case cmd == macho.LoadCmdSegment64 && string(bytes.TrimRight(b[off+8:off+24], "\x00")) == "__LINKEDIT":
			linkedit = off
		case cmd == macho.LoadCmdSymtab:
			strEnd = int64(le.Uint32(b[off+16:])) + int64(le.Uint32(b[off+20:]))
			clear(b[off+20:][:4]) // strsize
		}
	}
	if linkedit == 0 {
		return nil, false, errors.New("it has no __LINKEDIT segment")
	}
	clear(b[linkedit+32:][:8]) // vmsize
	clear(b[linkedit+48:][:8]) // filesize
	if sig == 0 {
		return b, false, nil
	}
	at, size := int64(le.Uint32(b[sig+8:])), int64(le.Uint32(b[sig+12:]))
	if at+size != int64(len(b)) {
		return nil, false, errors.New("its signature does not run to the end of the file")
	}
	if at < strEnd {
		return nil, false, errors.New("its signature starts inside the string table")
	}
	clear(b[sig:][:16])
	le.PutUint32(b[16:], f.Ncmd-1)
	le.PutUint32(b[20:], f.Cmdsz-16)
	return b[:at], true, nil
}

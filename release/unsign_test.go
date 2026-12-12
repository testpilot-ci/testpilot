package main

import (
	"bytes"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var le = binary.LittleEndian

// build builds a small program for goos and goarch as release/build.sh
// builds Testpilot.
func build(t *testing.T, goos, goarch string) []byte {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() { println(\"hello\") }\n"), 0o644)
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w", "-o", "out", "main.go")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pad(b []byte, n int) []byte {
	for len(b)%n != 0 {
		b = append(b, 0)
	}
	return b
}

// signPE signs as signtool does. It aligns the end of the file to 8 bytes,
// appends a certificate table, points the security entry at it and sets
// the checksum.
func signPE(t *testing.T, b []byte) []byte {
	dir := securityEntry(b)
	s := pad(bytes.Clone(b), 8)
	table := pad(append(le.AppendUint32(nil, 0), []byte("\x00\x02\x02\x00pretend PKCS#7 signed data")...), 8)
	le.PutUint32(table, uint32(len(table)))
	le.PutUint32(s[dir:], uint32(len(s)))
	le.PutUint32(s[dir+4:], uint32(len(table)))
	le.PutUint32(s[int(le.Uint32(b[0x3c:]))+24+64:], 0x5eed)
	return append(s, table...)
}

// signMachO signs as codesign_allocate and codesign do. Its signature
// starts at the end of the string table, which it pads to a page, in place
// of any there. If there is no LC_CODE_SIGNATURE, it adds one after the
// last load command. __LINKEDIT then ends at the end of the signature.
func signMachO(t *testing.T, b []byte) []byte {
	f, err := macho.NewFile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	s := bytes.Clone(b)
	sig, linkedit, symtab, end := loads(s)
	strEnd := int(le.Uint32(s[symtab+16:]) + le.Uint32(s[symtab+20:]))
	if sig == 0 {
		sig = end
		if !bytes.Equal(s[sig:sig+16], make([]byte, 16)) {
			t.Fatal("no room for a load command")
		}
		le.PutUint32(s[sig:], 0x1d)
		le.PutUint32(s[sig+4:], 16)
		le.PutUint32(s[16:], f.Ncmd+1)
		le.PutUint32(s[20:], f.Cmdsz+16)
	}
	s = pad(s[:strEnd], 4096)
	le.PutUint32(s[symtab+20:], uint32(len(s))-le.Uint32(s[symtab+16:]))
	blob := []byte("pretend code directory and CMS signature, longer than Go's own")
	le.PutUint32(s[sig+8:], uint32(len(s)))
	le.PutUint32(s[sig+12:], uint32(len(blob)))
	s = append(s, blob...)
	size := uint64(len(s)) - le.Uint64(s[linkedit+40:])
	le.PutUint64(s[linkedit+48:], size)
	le.PutUint64(s[linkedit+32:], (size+0x3fff)&^0x3fff)
	return s
}

// Each kind of program signed as a signer does is the same as its build,
// and each way of changing it or hiding data in it is refused.
func TestUnsign(t *testing.T) {
	if testing.Short() {
		t.Skip("builds four programs")
	}
	for _, c := range []struct {
		goos, goarch string
		sign         func(*testing.T, []byte) []byte
	}{
		{"windows", "amd64", signPE},
		{"windows", "arm64", signPE},
		{"darwin", "amd64", signMachO},
		{"darwin", "arm64", signMachO},
	} {
		built := build(t, c.goos, c.goarch)
		signed := c.sign(t, built)
		check := func(why string, s []byte, want string) {
			t.Helper()
			err := same(bytes.Clone(s), bytes.Clone(built))
			if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
				t.Errorf("%s/%s %s: want %q, got %v", c.goos, c.goarch, why, want, err)
			}
		}
		check("signed", signed, "")
		if c.goos+"/"+c.goarch != "darwin/arm64" { // Go's linker signs those itself
			check("unsigned", built, "it has no signature")
		}

		changed := bytes.Clone(signed)
		changed[len(changed)/3] ^= 1
		check("with a byte changed", changed, "differs from the build")

		after := append(bytes.Clone(signed), "hidden"...)
		check("with data after the signature", after, "does not run to the end of the file")

		// A signature that starts inside the program, so that it takes the
		// place of the program's own last bytes.
		inside := bytes.Clone(signed)
		if c.goos == "windows" {
			at := peInside(built)
			inside = inside[:len(built)]
			le.PutUint32(inside[securityEntry(built):], at)
			le.PutUint32(inside[securityEntry(built)+4:], uint32(len(inside))-at)
			check("with its table inside a section", inside, "starts inside the program")
		} else {
			sig, _, symtab, _ := loads(inside)
			at := le.Uint32(inside[symtab+16:]) + 8
			le.PutUint32(inside[sig+8:], at)
			le.PutUint32(inside[sig+12:], uint32(len(inside))-at)
			check("with its data inside the string table", inside, "starts inside the string table")
		}
	}
}

// securityEntry gives the offset of the security entry of the data
// directory of a 64-bit Windows program.
func securityEntry(b []byte) int {
	return int(le.Uint32(b[0x3c:])) + 24 + 112 + 8*pe.IMAGE_DIRECTORY_ENTRY_SECURITY
}

// peInside gives an offset inside the last section of a Windows program.
func peInside(b []byte) uint32 {
	f, _ := pe.NewFile(bytes.NewReader(b))
	s := f.Sections[len(f.Sections)-1]
	return s.Offset + s.Size/2
}

// loads gives the offsets of the LC_CODE_SIGNATURE, __LINKEDIT and
// LC_SYMTAB load commands of a macOS program, and the end of them all.
func loads(b []byte) (sig, linkedit, symtab, off int) {
	off = 32
	for range le.Uint32(b[16:]) {
		switch le.Uint32(b[off:]) {
		case 0x1d:
			sig = off
		case uint32(macho.LoadCmdSymtab):
			symtab = off
		case uint32(macho.LoadCmdSegment64):
			if strings.HasPrefix(string(b[off+8:off+24]), "__LINKEDIT") {
				linkedit = off
			}
		}
		off += int(le.Uint32(b[off+4:]))
	}
	return
}

package signature

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Matbe34/lankir/internal/signature/types"
	"github.com/digitorus/pdf"
	"github.com/digitorus/pdfsign/verify"
)

// duplicate says how a later update reuses the signed file's signature in
// more fields.
type duplicate struct {
	toEOF  bool // the copy's /ByteRange claims to reach the new end of file
	shared bool // the new field's /V is a reference to the signature object itself
	first  bool // the new fields come before the signed one in /Fields
	broken bool // two copies whose /Contents differ from the signed one and each other
}

// forgeDuplicate appends an update to the signed file at src that adds
// fields holding its signature, as d says.
func forgeDuplicate(t *testing.T, src string, d duplicate) string {
	t.Helper()
	original, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	rdr, err := pdf.NewReader(bytes.NewReader(original), int64(len(original)))
	if err != nil {
		t.Fatal(err)
	}
	trailer := rdr.Trailer()
	root := trailer.Key("Root")
	field := root.Key("AcroForm").Key("Fields").Index(0)
	sig := field.Key("V")
	byteRange := sig.Key("ByteRange")
	holeStart, holeEnd := byteRange.Index(1).Int64(), byteRange.Index(2).Int64()
	size := uint32(trailer.Key("Size").Int64())
	prev := lastMatch(t, lastStartxref, original)
	pads := []string{""}
	if d.broken {
		pads = []string{"00", "0000"}
	}
	build := func(tail int64) []byte {
		var out bytes.Buffer
		out.Write(original)
		var refs []string
		var offsets []int
		for k, pad := range pads {
			value := fmt.Sprintf("%d 0 R", sig.GetPtr().GetID())
			if !d.shared {
				if !d.toEOF {
					tail = byteRange.Index(3).Int64()
				}
				contents := string(original[holeStart:holeEnd-1]) + pad + ">"
				value = fmt.Sprintf("<< /Type /Sig /Filter /Adobe.PPKLite /SubFilter /%s /ByteRange [0 %d %d %020d] /Contents %s >>",
					sig.Key("SubFilter").Name(), holeStart, holeEnd, tail, contents)
			}
			offsets = append(offsets, out.Len())
			fmt.Fprintf(&out, "%d 0 obj\n<< /FT /Sig /T (Copy%d) /V %s >>\nendobj\n", size+uint32(k), k, value)
			refs = append(refs, fmt.Sprintf("%d 0 R", size+uint32(k)))
		}
		fields := append([]string{fmt.Sprintf("%d 0 R", field.GetPtr().GetID())}, refs...)
		if d.first {
			fields = append(refs, fields[0])
		}
		catalogAt := out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n<< /Type /Catalog /Pages %d 0 R /AcroForm << /Fields [%s] /SigFlags 3 >> >>\nendobj\n",
			root.GetPtr().GetID(), root.Key("Pages").GetPtr().GetID(), strings.Join(fields, " "))
		xref := out.Len()
		fmt.Fprintf(&out, "xref\n%d 1\n%010d 00000 n \n%d %d\n", root.GetPtr().GetID(), catalogAt, size, len(pads))
		for _, at := range offsets {
			fmt.Fprintf(&out, "%010d 00000 n \n", at)
		}
		fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %d 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n",
			size+uint32(len(pads)), root.GetPtr().GetID(), prev, xref)
		return out.Bytes()
	}
	n := int64(len(build(0)))
	forged := build(n - holeEnd)
	p := filepath.Join(t.TempDir(), "forged.pdf")
	if err := os.WriteFile(p, forged, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A signature that a later update put in a second field is still one
// signature, shown once with a warning, whichever field comes first.
func TestForgedDuplicateSignature(t *testing.T) {
	s := NewSignatureService(nil)
	signed := filepath.Join(t.TempDir(), "signed.pdf")
	// A visible signature is an approval signature; the forged catalog below
	// would break an invisible (certifying) one's DocMDP permissions.
	if err := s.signPDFWithSigner(plainTestPDF(t), signed, newTestSigner(t), &types.Certificate{Name: "Test Signer"}, DefaultVisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]duplicate{
		"copy claiming the whole file": {toEOF: true},
		"exact copy":                   {},
		"exact copy listed first":      {first: true},
		"field sharing the signature":  {shared: true},
	} {
		t.Run(name, func(t *testing.T) {
			sigs, err := s.VerifySignaturesOffline(forgeDuplicate(t, signed, d))
			if err != nil {
				t.Fatal(err)
			}
			if len(sigs) != 1 {
				t.Fatalf("got %d signatures, want 1", len(sigs))
			}
			sig := sigs[0]
			if !sig.IsValid || sig.SignedBytes != fileSize(t, signed) {
				t.Errorf("IsValid=%v SignedBytes=%d; want valid, covering %d bytes", sig.IsValid, sig.SignedBytes, fileSize(t, signed))
			}
			if !strings.Contains(strings.Join(sig.Warnings, "; "), "2 signature fields hold this signature") {
				t.Errorf("warnings %q don't say two fields hold the signature", sig.Warnings)
			}
		})
	}
	// Fields whose /Contents differ hold no copy of the signature: each is
	// its own broken signature, shown apart.
	t.Run("two broken copies", func(t *testing.T) {
		sigs, err := s.VerifySignaturesOffline(forgeDuplicate(t, signed, duplicate{broken: true}))
		if err != nil {
			t.Fatal(err)
		}
		if len(sigs) != 3 || !sigs[0].IsValid || sigs[1].IsValid || sigs[2].IsValid {
			t.Fatalf("got %+v; want the signature valid and two invalid copies", sigs)
		}
		for _, sig := range sigs {
			if strings.Contains(strings.Join(sig.Warnings, "; "), "signature fields hold") {
				t.Errorf("warnings %q say fields share a signature", sig.Warnings)
			}
		}
	})
}

// An invalid signature's reason is its own error, not another signer's.
func TestInvalidSignatureNamesItsOwnError(t *testing.T) {
	signer := verify.Signer{ValidationErrors: []error{errors.New("its own error")}}
	info, _ := (&SignatureService{}).convertSignerToInfo(signer, false)
	if !strings.Contains(info.ValidationMessage, "its own error") {
		t.Errorf("ValidationMessage = %q", info.ValidationMessage)
	}
}

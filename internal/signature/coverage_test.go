package signature

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Matbe34/lankir/internal/signature/types"
	"github.com/digitorus/pdfsign"
	"github.com/digitorus/pdfsign/verify"
)

var (
	lastStartxref = regexp.MustCompile(`startxref\s+(\d+)\s+%%EOF\s*$`)
	sizeEntry     = regexp.MustCompile(`/Size (\d+)`)
	rootEntry     = regexp.MustCompile(`/Root (\d+) 0 R`)
)

// lastMatch is the last submatch of re in b, as a number.
func lastMatch(t *testing.T, re *regexp.Regexp, b []byte) int64 {
	t.Helper()
	all := re.FindAllSubmatch(b, -1)
	if len(all) == 0 {
		t.Fatalf("no %s in the PDF", re)
	}
	n, err := strconv.ParseInt(string(all[len(all)-1][1]), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// appendEdit copies src to a new file with an incremental update that gives
// the document a new information dictionary, as an editor's save would.
func appendEdit(t *testing.T, src string) string {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	prev := lastMatch(t, lastStartxref, b)
	size := lastMatch(t, sizeEntry, b)
	root := lastMatch(t, rootEntry, b)
	var out bytes.Buffer
	out.Write(b)
	obj := out.Len()
	fmt.Fprintf(&out, "%d 0 obj\n<< /Title (Edited) >>\nendobj\n", size)
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n%d 1\n%010d 00000 n \ntrailer\n<< /Size %d /Root %d 0 R /Info %d 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n",
		size, obj, size+1, root, size, prev, xref)
	p := filepath.Join(t.TempDir(), "edited.pdf")
	if err := os.WriteFile(p, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func fileSize(t *testing.T, p string) int64 {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// verifyN verifies p and wants n signatures, all cryptographically valid.
func verifyN(t *testing.T, s *SignatureService, p string, n int) []types.SignatureInfo {
	t.Helper()
	sigs, err := s.VerifySignaturesOffline(p)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if len(sigs) != n {
		t.Fatalf("got %d signatures, want %d", len(sigs), n)
	}
	for i, sig := range sigs {
		if !sig.IsValid {
			t.Errorf("signature %d invalid: %s", i, sig.ValidationMessage)
		}
	}
	return sigs
}

func TestSignatureCoverage(t *testing.T) {
	s := NewSignatureService(nil)
	signer := newTestSigner(t)
	cert := &types.Certificate{Name: "Test Signer"}
	sign := func(in string) string {
		t.Helper()
		out := filepath.Join(t.TempDir(), "signed.pdf")
		if err := s.signPDFWithSigner(in, out, signer, cert, DefaultInvisibleProfile(), "", ""); err != nil {
			t.Fatalf("sign: %v", err)
		}
		return out
	}
	first := sign(plainTestPDF(t))
	firstSize := fileSize(t, first)

	t.Run("one signature covers the file", func(t *testing.T) {
		sig := verifyN(t, s, first, 1)[0]
		if !sig.CoversDocument || sig.SignedBytes != firstSize {
			t.Errorf("CoversDocument=%v SignedBytes=%d, want true and %d", sig.CoversDocument, sig.SignedBytes, firstSize)
		}
	})

	t.Run("trailing whitespace is not a change", func(t *testing.T) {
		b, _ := os.ReadFile(first)
		p := filepath.Join(t.TempDir(), "newline.pdf")
		if err := os.WriteFile(p, append(b, "\r\n"...), 0o644); err != nil {
			t.Fatal(err)
		}
		if sig := verifyN(t, s, p, 1)[0]; !sig.CoversDocument {
			t.Error("a signature followed only by a newline must cover the document")
		}
	})

	t.Run("an edit after signing", func(t *testing.T) {
		if sig := verifyN(t, s, appendEdit(t, first), 1)[0]; sig.CoversDocument || sig.SignedBytes != firstSize {
			t.Errorf("CoversDocument=%v SignedBytes=%d, want false and %d", sig.CoversDocument, sig.SignedBytes, firstSize)
		}
	})

	for name, in := range map[string]string{
		"signed again":              first,
		"edited, then signed again": appendEdit(t, first),
	} {
		t.Run(name, func(t *testing.T) {
			out := sign(in)
			var covering, earlier int
			for _, sig := range verifyN(t, s, out, 2) {
				switch {
				case sig.CoversDocument && sig.SignedBytes == fileSize(t, out):
					covering++
				case !sig.CoversDocument && sig.SignedBytes == firstSize:
					earlier++
				default:
					t.Errorf("unexpected signature: CoversDocument=%v SignedBytes=%d", sig.CoversDocument, sig.SignedBytes)
				}
			}
			if covering != 1 || earlier != 1 {
				t.Errorf("got %d covering and %d earlier signatures, want 1 and 1", covering, earlier)
			}
		})
	}
}

func TestSignedRevision(t *testing.T) {
	s := NewSignatureService(nil)
	signer := newTestSigner(t)
	cert := &types.Certificate{Name: "Test Signer"}
	first := filepath.Join(t.TempDir(), "first.pdf")
	if err := s.signPDFWithSigner(plainTestPDF(t), first, signer, cert, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	edited := appendEdit(t, first)

	p, err := s.SignedRevision(edited, fileSize(t, first))
	if err != nil {
		t.Fatalf("SignedRevision: %v", err)
	}
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	want, _ := os.ReadFile(first)
	if got, _ := os.ReadFile(p); !bytes.Equal(got, want) {
		t.Errorf("the signed version is %d bytes, want the %d of the signed file", len(got), len(want))
	}
	if sig := verifyN(t, s, p, 1)[0]; !sig.CoversDocument {
		t.Error("the signed version must be covered by its signature")
	}

	for _, n := range []int64{0, fileSize(t, first) - 1, fileSize(t, edited) + 1} {
		if p, err := s.SignedRevision(edited, n); err == nil {
			t.Errorf("SignedRevision(%d) = %s, want an error: no signature ends there", n, p)
		}
	}
}

func TestSignedRangeShape(t *testing.T) {
	// A 40-byte file: "AAAA<0f0F>" signs around its hole, then trailing bytes.
	file := []byte("AAAAAAAAAA<0f0F>BBBBBBBBBB%%EOF\nCCCCCCCC")
	end := int64(31) // just after "%%EOF"
	for _, tt := range []struct {
		name      string
		byteRange []int64
		wantEnd   int64
	}{
		{"the hole is the /Contents string", []int64{0, 10, 16, end - 16}, end},
		{"the hole is its hex digits, the brackets signed", []int64{0, 11, 15, end - 15}, end},
		{"three ranges", []int64{0, 5, 10, 0, 16, end - 16}, 0},
		{"a range not starting at 0", []int64{2, 8, 16, end - 16}, 0},
		{"the hole holds more than hex", []int64{0, 9, 16, end - 16}, 0},
		{"an empty hole", []int64{0, 10, 10, end - 10}, 0},
		{"no range", nil, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := signedRangeEnd(bytes.NewReader(file), int64(len(file)), tt.byteRange); got != tt.wantEnd {
				t.Errorf("signedRangeEnd(%v) = %d, want %d", tt.byteRange, got, tt.wantEnd)
			}
		})
	}

	// Holes of the bracketed shape: each file is "AAAAAAAAAA" + hole + "BBBBB".
	for _, tt := range []struct {
		name, hole string
		want       bool
	}{
		{"hex", "<0f0F>", true},
		{"hex with whitespace", "<0f\n0F 00>", true},
		{"a byte that isn't hex", "<0f)Tj(0F>", false},
		{"bytes after the closing bracket", "<0f0F>B", false},
		{"no closing bracket", "<0f0F", false},
		{"no digits", "<>", false},
		{"no opening bracket", " 0f0F>", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file := []byte("AAAAAAAAAA" + tt.hole + "BBBBB")
			end := int64(len(file))
			br := []int64{0, 10, 10 + int64(len(tt.hole)), 5}
			if got := signedRangeEnd(bytes.NewReader(file), end, br) == end; got != tt.want {
				t.Errorf("hole %q accepted = %v, want %v", tt.hole, got, tt.want)
			}
		})
	}

	// The digits alone as the hole, the brackets around them signed.
	for _, tt := range []struct {
		name, file string
		want       bool
	}{
		{"bracketed", "AAAAAAAAA<0f0F>BBBB", true},
		{"no bracket after", "AAAAAAAAA<0f0FBBBBB", false},
		{"no bracket before", "AAAAAAAAAA0f0F>BBBB", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			end := int64(len(tt.file))
			if got := signedRangeEnd(strings.NewReader(tt.file), end, []int64{0, 10, 14, end - 14}) == end; got != tt.want {
				t.Errorf("file %q accepted = %v, want %v", tt.file, got, tt.want)
			}
		})
	}
}

func TestOnlyWhitespaceAfter(t *testing.T) {
	file := []byte("%%EOF\r\n \t\x00\f")
	if !onlyWhitespaceAfter(bytes.NewReader(file), int64(len(file)), 5) {
		t.Error("whitespace after the range must count as covered")
	}
	file = append(file, 'x')
	if onlyWhitespaceAfter(bytes.NewReader(file), int64(len(file)), 5) {
		t.Error("a byte that isn't whitespace after the range must count as a change")
	}
}

// pdfsign returns signatures in the order it finds them: the legacy and the
// fluent verifier must agree on it, and a change would swap these ranges.
func TestSignedBytesFollowSigningOrder(t *testing.T) {
	s := NewSignatureService(nil)
	signer := newTestSigner(t)
	cert := &types.Certificate{Name: "Test Signer"}
	first := filepath.Join(t.TempDir(), "first.pdf")
	if err := s.signPDFWithSigner(plainTestPDF(t), first, signer, cert, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(t.TempDir(), "second.pdf")
	if err := s.signPDFWithSigner(first, second, signer, cert, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	sigs := verifyN(t, s, second, 2)
	if sigs[0].SignedBytes != fileSize(t, first) || sigs[1].SignedBytes != fileSize(t, second) {
		t.Errorf("SignedBytes = %d, %d; want %d, %d", sigs[0].SignedBytes, sigs[1].SignedBytes, fileSize(t, first), fileSize(t, second))
	}
}

func TestPairRanges(t *testing.T) {
	leaf := newTestSigner(t).cert
	other := newTestSigner(t).cert
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	signer := verify.Signer{Name: "Alice", SignatureTime: &at, Certificates: []verify.Certificate{{Certificate: leaf}}}
	result := pdfsign.SignatureVerifyResult{
		SignatureInfo: pdfsign.SignatureInfo{SignerName: "Alice", SigningTime: at, Certificate: leaf, ByteRange: [4]int64{0, 10, 20, 30}},
	}
	if ranges, ok := pairRanges([]pdfsign.SignatureVerifyResult{result}, []verify.Signer{signer}); !ok || ranges[0] != result.ByteRange {
		t.Fatalf("pairRanges = %v, %v; want the result's range", ranges, ok)
	}
	later := at.Add(time.Second)
	for name, r := range map[string]pdfsign.SignatureVerifyResult{
		"another name":        {SignatureInfo: pdfsign.SignatureInfo{SignerName: "Bob", SigningTime: at, Certificate: leaf}},
		"another certificate": {SignatureInfo: pdfsign.SignatureInfo{SignerName: "Alice", SigningTime: at, Certificate: other}},
		"another time":        {SignatureInfo: pdfsign.SignatureInfo{SignerName: "Alice", SigningTime: later, Certificate: leaf}},
		"no certificate":      {SignatureInfo: pdfsign.SignatureInfo{SignerName: "Alice", SigningTime: at}},
	} {
		if _, ok := pairRanges([]pdfsign.SignatureVerifyResult{r}, []verify.Signer{signer}); ok {
			t.Errorf("%s: paired, want a mismatch", name)
		}
	}
	noCert := verify.Signer{Name: "Alice", SignatureTime: &at}
	if _, ok := pairRanges([]pdfsign.SignatureVerifyResult{{SignatureInfo: pdfsign.SignatureInfo{SignerName: "Alice", SigningTime: at}}}, []verify.Signer{noCert}); !ok {
		t.Error("a signer without a certificate in both runs didn't pair")
	}
	if _, ok := pairRanges(nil, []verify.Signer{signer}); ok {
		t.Error("a missing result paired, want a mismatch")
	}
}

// When the fluent pass can't be paired with the legacy one, a signature keeps
// its verdict and its coverage is unknown.
func TestCoverageUnknownKeepsValidity(t *testing.T) {
	s := NewSignatureService(nil)
	p := filepath.Join(t.TempDir(), "signed.pdf")
	if err := s.signPDFWithSigner(plainTestPDF(t), p, newTestSigner(t), &types.Certificate{Name: "Test Signer"}, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	fluentSignatures = func(io.ReaderAt, int64) ([]pdfsign.SignatureVerifyResult, error) { return nil, nil }
	defer func() { fluentSignatures = verifyFluent }()
	sig := verifyN(t, s, p, 1)[0]
	if !sig.CoverageUnknown || sig.CoversDocument || sig.SignedBytes != 0 {
		t.Errorf("CoverageUnknown=%v CoversDocument=%v SignedBytes=%d; want true, false, 0", sig.CoverageUnknown, sig.CoversDocument, sig.SignedBytes)
	}
}

// A signature broken before pdfsign reads its certificate must not cost the
// others their coverage.
func TestCoverageNextToABrokenSignature(t *testing.T) {
	s := NewSignatureService(nil)
	signer := newTestSigner(t)
	cert := &types.Certificate{Name: "Test Signer"}
	first := filepath.Join(t.TempDir(), "first.pdf")
	if err := s.signPDFWithSigner(plainTestPDF(t), first, signer, cert, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(b, []byte("612 792"), []byte("613 792"), 1)
	if bytes.Equal(tampered, b) {
		t.Fatal("no MediaBox to change")
	}
	if err := os.WriteFile(first, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(t.TempDir(), "second.pdf")
	if err := s.signPDFWithSigner(first, second, signer, cert, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	sigs, err := s.VerifySignaturesOffline(second)
	if err != nil || len(sigs) != 2 {
		t.Fatalf("verify = %d signatures, %v; want 2", len(sigs), err)
	}
	if sigs[0].IsValid {
		t.Error("the tampered signature verifies")
	}
	if last := sigs[1]; !last.IsValid || last.CoverageUnknown || !last.CoversDocument || last.SignedBytes != fileSize(t, second) {
		t.Errorf("last signature: valid=%v unknown=%v covers=%v SignedBytes=%d; want it to cover all %d bytes",
			last.IsValid, last.CoverageUnknown, last.CoversDocument, last.SignedBytes, fileSize(t, second))
	}
}

// Verifying must return on a page tree that lists itself as a kid.
func TestVerifyCyclicPageTree(t *testing.T) {
	s := NewSignatureService(nil)
	signed := filepath.Join(t.TempDir(), "signed.pdf")
	if err := s.signPDFWithSigner(plainTestPDF(t), signed, newTestSigner(t), &types.Certificate{Name: "Test Signer"}, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(signed)
	if err != nil {
		t.Fatal(err)
	}
	prev := lastMatch(t, lastStartxref, b)
	size := lastMatch(t, sizeEntry, b)
	root := lastMatch(t, rootEntry, b)
	var out bytes.Buffer
	out.Write(b)
	obj := out.Len()
	out.WriteString("2 0 obj\n<< /Type /Pages /Kids [2 0 R 2 0 R 3 0 R] /Count 1 >>\nendobj\n")
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n2 1\n%010d 00000 n \ntrailer\n<< /Size %d /Root %d 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n", obj, size, root, prev, xref)
	cyclic := filepath.Join(t.TempDir(), "cyclic.pdf")
	if err := os.WriteFile(cyclic, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := s.VerifySignaturesOffline(cyclic)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("verifying did not return")
	}
}

// Viewing the same signed version again reuses its file, and the copies go
// when the service shuts down.
func TestSignedRevisionReusedAndRemoved(t *testing.T) {
	s := NewSignatureService(nil)
	first := filepath.Join(t.TempDir(), "first.pdf")
	if err := s.signPDFWithSigner(plainTestPDF(t), first, newTestSigner(t), &types.Certificate{Name: "Test Signer"}, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	edited := appendEdit(t, first)
	p1, err := s.SignedRevision(edited, fileSize(t, first))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.SignedRevision(edited, fileSize(t, first))
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Errorf("second view wrote %s, want the first copy %s", p2, p1)
	}
	if err := s.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p1); !os.IsNotExist(err) {
		t.Errorf("after shutdown %s: %v, want it removed", p1, err)
	}
}

// Two views of the same version at once (a double click) both get the whole,
// verified copy.
func TestSignedRevisionConcurrent(t *testing.T) {
	signer := newTestSigner(t)
	first := filepath.Join(t.TempDir(), "first.pdf")
	if err := NewSignatureService(nil).signPDFWithSigner(plainTestPDF(t), first, signer, &types.Certificate{Name: "Test Signer"}, DefaultInvisibleProfile(), "", ""); err != nil {
		t.Fatal(err)
	}
	edited := appendEdit(t, first)
	want := fileSize(t, first)
	for round := 0; round < 20; round++ {
		s := NewSignatureService(nil)
		results := make(chan error, 2)
		for range 2 {
			go func() {
				p, err := s.SignedRevision(edited, want)
				if err == nil {
					var st os.FileInfo
					if st, err = os.Stat(p); err == nil && st.Size() != want {
						err = fmt.Errorf("%s has %d bytes, want %d", p, st.Size(), want)
					}
				}
				results <- err
			}()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Errorf("round %d: %v", round, err)
			}
		}
		_ = s.ServiceShutdown()
	}
}

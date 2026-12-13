package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPickDownload(t *testing.T) {
	epub := []BookFile{{ID: 1, Format: "epub"}}
	cases := []struct {
		title   string
		files   []BookFile
		kobo    bool
		want    string
		convert bool
	}{
		{"Les Piliers de la Terre", epub, true, "Les-Piliers-de-la-Terre.kepub.epub", true},
		{"Un palais de colère et de brume", epub, false, "Un-palais-de-colere-et-de-brume.epub", false},
		{"L'Été (2003) !", epub, false, "L-Ete-2003.epub", false},
		{"日本", epub, false, "livre-7.epub", false},
		{"Natif", []BookFile{{ID: 2, Format: "kepub"}}, true, "Natif.kepub.epub", false},
		{"Scan", []BookFile{{ID: 3, Format: "pdf"}}, true, "Scan.pdf", false}, // jamais converti
	}
	for _, c := range cases {
		_, convert, name, ok := pickDownload(Book{ID: 7, Title: c.title, Files: c.files}, c.kobo)
		if !ok || name != c.want || convert != c.convert {
			t.Errorf("pickDownload(%q, kobo=%v) = %q convert=%v, want %q convert=%v", c.title, c.kobo, name, convert, c.want, c.convert)
		}
	}
}

func TestFetchNav(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom">
<entry><title>Kingsbridge</title><content type="text">5 books</content>
  <link rel="subsection" href="/api/v1/opds/catalog?seriesId=892"/></entry>
<entry><title>Albert Camus</title><content type="text">1 books</content>
  <link rel="subsection" href="/api/v1/opds/catalog?author=Albert%20Camus"/></entry>
</feed>`)
	}))
	defer srv.Close()
	items, err := newOpdsClient(srv.URL, "u", "p").fetchNav("/x")
	if err != nil {
		t.Fatal(err)
	}
	want := []navItem{
		{Title: "Albert Camus", Count: 1, Link: "/?author=Albert+Camus"},
		{Title: "Kingsbridge", Count: 5, Link: "/?series_id=892"},
	}
	if fmt.Sprint(items) != fmt.Sprint(want) {
		t.Errorf("fetchNav = %v, want %v", items, want)
	}
}

func TestPickFile(t *testing.T) {
	files := []BookFile{{ID: 1, Format: "epub"}, {ID: 2, Format: "kepub"}}
	if f, _ := pickFile(files, true); f.ID != 2 {
		t.Errorf("Kobo doit préférer le kepub, reçu %d", f.ID)
	}
	if f, _ := pickFile(files, false); f.ID != 1 {
		t.Errorf("hors Kobo, l'epub d'abord, reçu %d", f.ID)
	}
}

func TestToKepubRejectsOversizedDeclaredSize(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, size := range []uint64{10, math.MaxUint64} { // la 2e ferait déborder une somme naïve
		w, err := zw.CreateRaw(&zip.FileHeader{Name: fmt.Sprint(size), Method: zip.Store, UncompressedSize64: size})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("x"))
	}
	zw.Close()
	if _, err := toKepub(context.Background(), &buf); err == nil || !strings.Contains(err.Error(), "trop gros") {
		t.Fatalf("attendu un refus « trop gros », reçu %v", err)
	}
}

func TestGrayThumb(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 377, 600))
	for i := range src.Pix {
		src.Pix[i] = 200 // gris clair uniforme, alpha opaque
	}
	var in bytes.Buffer
	jpeg.Encode(&in, src, nil)
	out, err := grayThumb(in.Bytes(), 300)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	g, ok := img.(*image.Gray)
	if !ok || g.Bounds().Dx() != 300 || g.Bounds().Dy() != 477 {
		t.Fatalf("attendu Gray 300x477, reçu %T %v", img, img.Bounds())
	}
	if v := g.GrayAt(150, 238).Y; v < 195 || v > 205 {
		t.Errorf("luminance %d, attendu ~200", v)
	}
}

func TestGrayThumbRejectsHugeDeclaredSize(t *testing.T) {
	var in bytes.Buffer
	jpeg.Encode(&in, image.NewGray(image.Rect(0, 0, 8, 8)), nil)
	b := in.Bytes()
	// Réécrit les dimensions du marqueur SOF0 (FFC0) : 60000x60000.
	i := bytes.Index(b, []byte{0xFF, 0xC0})
	b[i+5], b[i+6], b[i+7], b[i+8] = 0xEA, 0x60, 0xEA, 0x60
	if _, err := grayThumb(b, 300); err == nil || !strings.Contains(err.Error(), "trop grande") {
		t.Fatalf("attendu un refus « trop grande », reçu %v", err)
	}
}

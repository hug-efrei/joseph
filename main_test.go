package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestDownloadName(t *testing.T) {
	cases := []struct {
		title string
		kobo  bool
		want  string
	}{
		{"Les Piliers de la Terre", true, "Les-Piliers-de-la-Terre.kepub.epub"},
		{"Un palais de colère et de brume", false, "Un-palais-de-colere-et-de-brume.epub"},
		{"L'Été (2003) !", false, "L-Ete-2003.epub"},
		{"日本", false, "livre-7.epub"},
	}
	for _, c := range cases {
		if got := downloadName(Book{ID: 7, Title: c.title}, c.kobo); got != c.want {
			t.Errorf("downloadName(%q) = %q, want %q", c.title, got, c.want)
		}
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

package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"html/template"
	"image"
	"image/jpeg"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/pgaskin/kepubify/v4/kepub"
	"golang.org/x/text/unicode/norm"
)

// Configuration par défaut
var (
	Port         = getEnv("PORT", "8080")
	CacheDir     = getEnv("CACHE_DIR", "/data/cache/covers")
	BooksPerPage = getEnvInt("BOOKS_PER_PAGE", 24)
)

// Book est le modèle affiché par les templates. Il est reconstruit à chaque
// requête à partir d'une entrée du flux OPDS BookOrbit — voir bookorbit.go.
type Book struct {
	ID            int
	Title         string
	Author        string // tous les auteurs joints par " & ", pour l'affichage
	PrimaryAuthor string // premier auteur, utilisé pour le lien "parcourir par auteur"
	Series        string
	SeriesID      int
	SeriesIndex   float64
	Description   string // texte brut (BookOrbit retire le HTML)
	Files         []BookFile
}

type BookFile struct {
	ID     int
	Format string // "epub", "kepub", "pdf", ... (tel que renvoyé par BookOrbit)
}

var tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"dl": downloadPath,
}).ParseGlob("templates/*.html"))

// render envoie la page compressée en gzip quand le navigateur l'accepte
// (~12 Ko → ~3 Ko : le wifi des Kobo est lent).
func render(w http.ResponseWriter, r *http.Request, name string, data any) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("template %s : %v", name, err)
		http.Error(w, "Erreur d'affichage", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "Accept-Encoding")
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Write(buf.Bytes())
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	gz := gzip.NewWriter(w)
	gz.Write(buf.Bytes())
	gz.Close()
}

// statusWriter retient le code HTTP pour le log.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// logRequests : HH:MM:SS | STATUS | METHOD | LATENCY | PATH
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		fmt.Printf("%s | %d | %s | %v | %s\n", start.Format("15:04:05"), sw.status, r.Method,
			time.Since(start).Round(time.Microsecond), r.URL.RequestURI())
	})
}

func main() {
	client := newOpdsClient(requireEnv("BOOKORBIT_URL"), requireEnv("BOOKORBIT_OPDS_USER"), requireEnv("BOOKORBIT_OPDS_PASSWORD"))

	if err := os.MkdirAll(CacheDir, 0755); err != nil {
		log.Printf("⚠️  ERREUR : Impossible de créer le dossier cache : %v", err)
	}
	if err := client.Ping(); err != nil {
		log.Printf("⚠️  BookOrbit (%s) injoignable au démarrage : %v — nouvelle tentative à la prochaine requête", client.baseURL, err)
	} else {
		log.Printf("✅ Connecté à BookOrbit : %s", client.baseURL)
	}

	cache := newBookCache(5000)
	mux := http.NewServeMux()

	// Accueil : liste paginée, avec recherche ou filtre auteur/série.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		query, author, lastPage := q.Get("q"), q.Get("author"), q.Get("last_page")
		seriesID, _ := strconv.Atoi(q.Get("series_id"))
		page, _ := strconv.Atoi(q.Get("page"))
		if page < 1 {
			page = 1
		}

		pageSize := BooksPerPage
		if isSmallScreen(r.UserAgent()) {
			pageSize = 8 // 2 lignes sur Kobo (4 cols) ou 4 lignes sur mobile (2 cols)
		}

		var books []Book
		var total int
		var err error
		if seriesID > 0 {
			// L'ordre de BookOrbit dépend d'un réglage du compte OPDS : on trie
			// nous-mêmes la série par tome, puis on pagine.
			// shortcut: une série de plus de 100 livres est tronquée, paginer l'appel si ça arrive.
			books, _, err = client.fetchCatalog(catalogParams{Page: 1, Size: 100, SeriesID: seriesID})
			sort.SliceStable(books, func(i, j int) bool { return books[i].SeriesIndex < books[j].SeriesIndex })
			total = len(books)
			cache.PutAll(books)
			books = books[min((page-1)*pageSize, total):min(page*pageSize, total)]
		} else {
			books, total, err = client.fetchCatalog(catalogParams{Page: page, Size: pageSize, Query: query, Author: author})
			cache.PutAll(books)
		}
		if err != nil {
			log.Printf("bookorbit: %v", err)
			http.Error(w, "BookOrbit est injoignable, réessaie dans un instant.", http.StatusBadGateway)
			return
		}

		filter := ""
		switch {
		case seriesID > 0 && len(books) > 0:
			filter = "Série : " + books[0].Series
		case seriesID > 0:
			filter = "Série"
		case author != "":
			filter = "Auteur : " + author
		case query != "":
			filter = "Recherche : " + query
		}

		seriesIDStr := ""
		if seriesID > 0 {
			seriesIDStr = strconv.Itoa(seriesID)
		}
		render(w, r, "index.html", map[string]any{
			"Books": books, "Query": query, "Author": author, "SeriesID": seriesIDStr, "Filter": filter,
			"Page": page, "HasNext": page*pageSize < total, "PrevPage": page - 1, "NextPage": page + 1,
			"ShowSearch": q.Get("search_mode") == "true", "LastPage": lastPage,
			"Kobo": isKobo(r.UserAgent()),
		})
	})

	// Choix d'un filtre : listes des séries et des auteurs.
	mux.HandleFunc("GET /filtres", func(w http.ResponseWriter, r *http.Request) {
		// Les deux listes en parallèle : la page s'affiche en un aller-retour.
		var authors []navItem
		var authErr error
		done := make(chan struct{})
		go func() {
			authors, authErr = client.fetchNav("/api/v1/opds/authors")
			close(done)
		}()
		series, err := client.fetchNav("/api/v1/opds/series")
		<-done
		if err == nil {
			err = authErr
		}
		if err == nil {
			render(w, r, "filters.html", map[string]any{"Series": series, "Authors": authors})
			return
		}
		log.Printf("bookorbit: %v", err)
		http.Error(w, "BookOrbit est injoignable, réessaie dans un instant.", http.StatusBadGateway)
	})

	// Détails d'un livre.
	mux.HandleFunc("GET /book/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		book, ok := cache.Get(id)
		if !ok {
			http.Error(w, "Livre introuvable — reviens à la liste et réessaie (le cache a peut-être expiré).", http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		render(w, r, "book.html", map[string]any{
			"Book": book, "Kobo": isKobo(r.UserAgent()),
			"BackQuery": q.Get("q"), "BackPage": q.Get("page"), "BackSearchMode": q.Get("search_mode"),
			"BackAuthor": q.Get("author"), "BackSeriesID": q.Get("series_id"),
		})
	})

	// Couverture : proxy + cache disque de la miniature BookOrbit
	// (cache vidé par install.sh à chaque mise à jour). Sur Kobo, version
	// niveaux de gris réduite : ~4x plus légère et plus rapide à décoder.
	mux.HandleFunc("GET /cover/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		kobo := isKobo(r.UserAgent())
		name := strconv.Itoa(id) + ".jpg"
		if kobo {
			name = strconv.Itoa(id) + "-kobo.jpg"
		}
		cachePath := filepath.Join(CacheDir, name)
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.Header().Set("Vary", "User-Agent")
		if _, err := os.Stat(cachePath); err == nil {
			http.ServeFile(w, r, cachePath)
			return
		}

		resp, err := client.proxyGet(fmt.Sprintf("/api/v1/opds/%d/thumbnail", id))
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if kobo {
			if gray, err := grayThumb(body, koboCoverWidth); err == nil {
				body = gray
			} else {
				log.Printf("cover %d : conversion gris impossible : %v", id, err)
			}
		}
		if err := os.WriteFile(cachePath, body, 0644); err != nil {
			log.Printf("cover %d : cache impossible : %v", id, err)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(body)
	})

	// Téléchargement — un seul bouton : le format dépend de l'appareil.
	// Kobo → kepub (fichier kepub natif, sinon EPUB converti à la volée),
	// tout le reste (iPhone, ordinateur…) → EPUB. Le nom de fichier est aussi
	// dans l'URL (/download/12/Titre.kepub.epub) : le navigateur Kobo se fie à
	// l'extension de l'URL plus qu'aux en-têtes.
	download := func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		book, ok := cache.Get(id)
		if !ok {
			http.Error(w, "Livre introuvable — reviens à la liste et réessaie.", http.StatusNotFound)
			return
		}
		file, convert, name, found := pickDownload(book, isKobo(r.UserAgent()))
		if !found {
			http.Error(w, "Aucun fichier disponible pour ce livre", http.StatusNotFound)
			return
		}

		resp, err := client.proxyGet(fmt.Sprintf("/api/v1/opds/%d/download?fileId=%d", id, file.ID))
		if err != nil {
			http.Error(w, "BookOrbit est injoignable, réessaie dans un instant.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusConflict:
			// BookOrbit prépare encore le fichier (livre tout juste importé).
			http.Error(w, "Livre en cours de préparation, réessaie dans une minute.", http.StatusConflict)
			return
		case resp.StatusCode != http.StatusOK:
			http.Error(w, fmt.Sprintf("Téléchargement impossible (BookOrbit HTTP %d).", resp.StatusCode), resp.StatusCode)
			return
		}

		contentType := resp.Header.Get("Content-Type")
		if file.Format == "epub" || file.Format == "kepub" {
			contentType = "application/epub+zip"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)

		if convert {
			out, err := toKepub(r.Context(), resp.Body)
			if err != nil {
				log.Printf("kepub: conversion du livre %d impossible : %v", id, err)
				http.Error(w, "Conversion Kobo impossible pour ce livre.", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(out)))
			w.Write(out)
			return
		}
		if v := resp.Header.Get("Content-Length"); v != "" {
			w.Header().Set("Content-Length", v)
		}
		io.Copy(w, resp.Body)
	}
	mux.HandleFunc("GET /download/{id}", download)
	mux.HandleFunc("GET /download/{id}/{name}", download)

	srv := &http.Server{
		Addr:              ":" + Port,
		Handler:           logRequests(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      5 * time.Minute, // laisse le temps aux gros téléchargements epub/kepub sur liaison lente (Kobo)
		IdleTimeout:       90 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("erreur serveur HTTP : %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("arrêt en cours…")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("arrêt forcé du serveur : %v", err)
	}
	log.Println("serveur arrêté proprement")
}

// pickFile choisit le fichier à télécharger selon la priorité de format :
// preferKepub=true  → kepub, sinon epub, sinon le premier disponible.
// preferKepub=false → epub, sinon kepub, sinon le premier disponible.
func pickFile(files []BookFile, preferKepub bool) (BookFile, bool) {
	first, second := "epub", "kepub"
	if preferKepub {
		first, second = "kepub", "epub"
	}
	if f, ok := findFormat(files, first); ok {
		return f, true
	}
	if f, ok := findFormat(files, second); ok {
		return f, true
	}
	if len(files) > 0 {
		return files[0], true
	}
	return BookFile{}, false
}

func findFormat(files []BookFile, format string) (BookFile, bool) {
	for _, f := range files {
		if strings.EqualFold(f.Format, format) {
			return f, true
		}
	}
	return BookFile{}, false
}

// pickDownload décide quoi envoyer : le fichier, s'il faut le convertir en
// kepub (Kobo + EPUB seulement) et le nom de fichier final.
func pickDownload(b Book, kobo bool) (file BookFile, convert bool, name string, ok bool) {
	file, ok = pickFile(b.Files, kobo)
	if !ok {
		return
	}
	convert = kobo && file.Format == "epub"
	ext := "." + file.Format
	if convert || file.Format == "kepub" {
		ext = ".kepub.epub"
	}
	return file, convert, fileBase(b) + ext, true
}

func downloadPath(b Book, kobo bool) string {
	_, _, name, ok := pickDownload(b, kobo)
	if !ok {
		return "/download/" + strconv.Itoa(b.ID)
	}
	return "/download/" + strconv.Itoa(b.ID) + "/" + name
}

func isKobo(userAgent string) bool {
	return strings.Contains(strings.ToLower(userAgent), "kobo")
}

func isSmallScreen(userAgent string) bool {
	ua := strings.ToLower(userAgent)
	for _, s := range []string{"kobo", "mobile", "android", "kindle", "ipad", "iphone"} {
		if strings.Contains(ua, s) {
			return true
		}
	}
	return false
}

// koboCoverWidth : une vignette fait ~1/4 de la largeur d'une Kobo (1072 à
// 1680 px), 300 px reste net sans gaspiller.
const koboCoverWidth = 300

// maxCoverPixels : 4000x6000, bien au-delà des miniatures BookOrbit (~377x600).
const maxCoverPixels = 4000 * 6000

// grayThumb réduit une couverture JPEG à width px de large en niveaux de
// gris (moyenne par bloc, formule de luminance de color.GrayModel).
func grayThumb(src []byte, width int) ([]byte, error) {
	// Les dimensions annoncées dans l'en-tête fixent la mémoire du décodage :
	// on les vérifie avant de décoder (un petit fichier peut annoncer 60000x60000).
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	if cfg.Width*cfg.Height > maxCoverPixels {
		return nil, fmt.Errorf("couverture trop grande (%dx%d)", cfg.Width, cfg.Height)
	}
	img, err := jpeg.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w := min(width, b.Dx())
	h := max(1, b.Dy()*w/b.Dx())
	dst := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0, y1 := b.Min.Y+y*b.Dy()/h, b.Min.Y+max((y+1)*b.Dy()/h, y*b.Dy()/h+1)
		for x := 0; x < w; x++ {
			x0, x1 := b.Min.X+x*b.Dx()/w, b.Min.X+max((x+1)*b.Dx()/w, x*b.Dx()/w+1)
			var sum, n uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					r, g, bl, _ := img.At(sx, sy).RGBA()
					sum += (19595*r + 38470*g + 7471*bl + 1<<15) >> 24
					n++
				}
			}
			dst.Pix[y*dst.Stride+x] = uint8(sum / n)
		}
	}
	var out bytes.Buffer
	// Qualité 60 : un écran e-ink n'affiche que 16 niveaux de gris.
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 60}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// maxEpubBytes borne la taille lue en mémoire pour la conversion kepub.
const maxEpubBytes = 200 << 20

// toKepub convertit un EPUB en KEPUB en mémoire (kepubify, même moteur que
// la synchro Kobo de BookOrbit).
func toKepub(ctx context.Context, r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxEpubBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxEpubBytes {
		return nil, fmt.Errorf("EPUB trop gros (> %d Mo)", maxEpubBytes>>20)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	// Garde-fou zip bomb : archive/zip refuse de lire plus que la taille
	// déclarée de chaque entrée, borner la somme déclarée suffit donc.
	var total uint64
	for _, f := range zr.File {
		if f.UncompressedSize64 > maxEpubBytes-total { // avant l'addition : pas de débordement
			return nil, fmt.Errorf("EPUB décompressé trop gros (> %d Mo)", maxEpubBytes>>20)
		}
		total += f.UncompressedSize64
	}
	var out bytes.Buffer
	if err := kepub.NewConverter().Convert(ctx, &out, zr); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// fileBase donne un nom ASCII sans espaces ("Les-Piliers-de-la-Terre") :
// pas d'encodage à faire dans l'URL ni dans Content-Disposition.
func fileBase(b Book) string {
	var sb strings.Builder
	dash := false
	for _, r := range norm.NFD.String(b.Title) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			sb.WriteRune(r)
			dash = false
		case unicode.Is(unicode.Mn, r): // accent détaché par NFD : on l'ignore
		case !dash && sb.Len() > 0:
			sb.WriteByte('-')
			dash = true
		}
	}
	name := strings.TrimSuffix(sb.String(), "-")
	if len(name) > 80 {
		name = strings.TrimSuffix(name[:80], "-")
	}
	if name == "" {
		name = "livre-" + strconv.Itoa(b.ID)
	}
	return name
}

func getEnv(key, fallback string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	value, exists := os.LookupEnv(key)
	if !exists {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		log.Printf("⚠️  %s invalide (%q), valeur par défaut %d utilisée", key, value, fallback)
		return fallback
	}
	return n
}

func requireEnv(key string) string {
	value, exists := os.LookupEnv(key)
	if !exists || value == "" {
		log.Fatalf("Erreur : variable d'environnement %s manquante", key)
	}
	return value
}

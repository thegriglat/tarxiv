package pdf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

func samplePDF(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "pdf", "sample.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func noPart(t *testing.T, dst string) {
	t.Helper()
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) {
		t.Errorf(".part left behind: %v", err)
	}
}

func TestDownload(t *testing.T) {
	data := samplePDF(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/pdf/2412.01234v2" {
			http.NotFound(w, r)
			return
		}
		if ua := r.Header.Get("User-Agent"); ua != "tarxiv-test" {
			t.Errorf("User-Agent = %q", ua)
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	d := NewDownloader(DownloaderOptions{UserAgent: "tarxiv-test", BaseURL: srv.URL + "/pdf/"})
	dst := filepath.Join(t.TempDir(), "sub", "2412.01234v2.pdf")
	p := model.Paper{ID: "2412.01234", Version: 2}
	if err := d.Download(context.Background(), p, dst); err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || len(got) != len(data) {
		t.Fatalf("dst: %d bytes, %v", len(got), err)
	}
	noPart(t, dst)

	// An existing valid file is reused without a request.
	if err := d.Download(context.Background(), p, dst); err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("hits = %d, want 1", n)
	}
}

func TestDownloadErrors(t *testing.T) {
	data := samplePDF(t)
	tests := []struct {
		name    string
		handler http.HandlerFunc
		check   func(error) bool
	}{
		{"404 is permanent", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) },
			func(err error) bool { return errors.Is(err, ErrNoPDF) }},
		{"410 is permanent", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusGone) },
			func(err error) bool { return errors.Is(err, ErrNoPDF) }},
		{"503 is retryable", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
			func(err error) bool { return !errors.Is(err, ErrNoPDF) && !errors.Is(err, ErrUnavailable) }},
		{"html is not a pdf", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>withdrawn</html>")) },
			func(err error) bool { return err != nil && !errors.Is(err, ErrNoPDF) }},
		{"too small", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("%PDF-1.5 tiny")) },
			func(err error) bool { return err != nil }},
		{"truncated body", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "999999")
			_, _ = w.Write(data[:4096])
		}, func(err error) bool { return errors.Is(err, ErrUnavailable) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()
			d := NewDownloader(DownloaderOptions{})
			dst := filepath.Join(t.TempDir(), "x.pdf")
			err := d.Download(context.Background(), model.Paper{ID: "x", PDFURL: srv.URL + "/x"}, dst)
			if err == nil || !tt.check(err) {
				t.Fatalf("err = %v", err)
			}
			if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
				t.Error("dst must not exist after an error")
			}
			noPart(t, dst)
		})
	}
}

func TestDownloadOffline(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // connection refused
	d := NewDownloader(DownloaderOptions{})
	err := d.Download(context.Background(), model.Paper{ID: "x", PDFURL: url + "/x"}, filepath.Join(t.TempDir(), "x.pdf"))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestDownloadCancel(t *testing.T) {
	data := samplePDF(t)
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "99999")
		_, _ = w.Write(data[:2048])
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	dst := filepath.Join(t.TempDir(), "x.pdf")
	err := NewDownloader(DownloaderOptions{}).Download(ctx, model.Paper{ID: "x", PDFURL: srv.URL}, dst)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
		t.Error("dst must not exist")
	}
	noPart(t, dst)
}

func TestDownloadReplacesInvalidFile(t *testing.T) {
	data := samplePDF(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(data) }))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "x.pdf")
	if err := os.WriteFile(dst, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NewDownloader(DownloaderOptions{}).Download(context.Background(), model.Paper{ID: "x", PDFURL: srv.URL}, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); len(got) != len(data) {
		t.Errorf("dst has %d bytes", len(got))
	}
}

package telegram

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteQRUsesBlocksWithoutEmbeddingTheURL(t *testing.T) {
	img := tinyQR()
	var buf bytes.Buffer
	if err := writeQR(&buf, img); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if strings.Contains(got, "tg://") || strings.Contains(got, "http") {
		t.Fatalf("glyph renderer embedded a url: %q", got)
	}
	if !strings.Contains(got, "█") && !strings.Contains(got, "▀") && !strings.Contains(got, "▄") {
		t.Fatalf("no blocks: %q", got)
	}
}

func TestGlyphs(t *testing.T) {
	if qrGlyph(true, true) != "█" || qrGlyph(true, false) != "▀" || qrGlyph(false, true) != "▄" || qrGlyph(false, false) != " " {
		t.Fatal(qrGlyph(true, false))
	}
}

func TestShowPrintsURLAndPNGWithoutGlyphsOnNarrowTerminal(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "qr-login.png")
	var buf bytes.Buffer
	var opened []string
	p := loginPresenter{
		out:       &buf,
		pngPath:   pngPath,
		isTTY:     true,
		termWidth: 40,
		lookPath: func(name string) (string, error) {
			if name != "termux-open" {
				t.Fatalf("looked up %s", name)
			}
			return "/data/data/com.termux/files/usr/bin/termux-open", nil
		},
		run: func(name string, args ...string) error {
			opened = append(opened, strings.Join(append([]string{name}, args...), " "))
			return nil
		},
	}
	url := "tg://login?token=abc"
	if err := p.show(url, tinyQR(), false); err != nil {
		t.Fatal(err)
	}
	if err := p.show("tg://login?token=refreshed", tinyQR(), true); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if !strings.Contains(got, "Ссылка для входа:\n"+url+"\n") {
		t.Fatalf("missing first url:\n%s", got)
	}
	if !strings.Contains(got, "Код обновлён.") || !strings.Contains(got, "tg://login?token=refreshed") {
		t.Fatalf("refresh missing:\n%s", got)
	}
	if strings.Contains(got, "█") || strings.Contains(got, "▀") || strings.Contains(got, "▄") {
		t.Fatalf("narrow terminal drew glyphs:\n%s", got)
	}
	abs, err := filepath.Abs(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "QR-картинка: "+abs) {
		t.Fatalf("path not printed:\n%s", got)
	}
	if len(opened) != 4 || !strings.Contains(opened[0], url) || !strings.Contains(opened[1], abs) {
		t.Fatalf("termux-open calls: %#v", opened)
	}
	file, err := os.Open(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoded, err := png.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 2 || decoded.Bounds().Dy() != 2 {
		t.Fatalf("png bounds %v", decoded.Bounds())
	}
	info, err := os.Stat(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("png mode %o", info.Mode().Perm())
	}
}

func TestShowSkipsTermuxOpenWhenMissingAndDrawsGlyphsWhenForced(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	called := false
	p := loginPresenter{
		out:           &buf,
		pngPath:       filepath.Join(dir, "qr-login.png"),
		forceTerminal: true,
		isTTY:         false,
		termWidth:     20,
		lookPath: func(string) (string, error) {
			return "", os.ErrNotExist
		},
		run: func(string, ...string) error {
			called = true
			return nil
		},
	}
	if err := p.show("tg://login?token=abc", tinyQR(), false); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("termux-open ran without a binary")
	}
	if !strings.Contains(buf.String(), "█") && !strings.Contains(buf.String(), "▀") {
		t.Fatalf("forced glyphs missing:\n%s", buf.String())
	}
}

func TestShowGlyphQRGate(t *testing.T) {
	img := tinyQR()
	if showGlyphQR(false, true, 40, img) {
		t.Fatal("narrow tty")
	}
	if showGlyphQR(false, false, 200, img) {
		t.Fatal("not a tty")
	}
	if !showGlyphQR(true, false, 0, img) {
		t.Fatal("flag should force glyphs")
	}
	if !showGlyphQR(false, true, glyphQRMinCols, img) {
		t.Fatal("wide tty")
	}
	wide := image.NewGray(image.Rect(0, 0, glyphQRMinCols+10, 2))
	if showGlyphQR(false, true, glyphQRMinCols, wide) {
		t.Fatal("qr wider than the terminal")
	}
}

func TestQRPNGPathSitsNextToSession(t *testing.T) {
	dir := t.TempDir()
	got, err := qrPNGPath(filepath.Join(dir, "bedolaga.session.json"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs(filepath.Join(dir, "qr-login.png"))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func tinyQR() image.Image {
	img := image.NewGray(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.Black)
	img.Set(1, 0, color.White)
	img.Set(0, 1, color.Black)
	img.Set(1, 1, color.White)
	return img
}

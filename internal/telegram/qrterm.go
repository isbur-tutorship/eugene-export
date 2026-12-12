package telegram

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// glyphQRMinCols is the narrowest terminal that may draw the half-block QR.
// Termux is usually narrower, and those glyphs stretch there, so the tg://
// URL and the PNG are the real login path.
const glyphQRMinCols = 100

// writeQR draws a QR image with half-block characters. It does not print the login URL.
func writeQR(w io.Writer, img image.Image) error {
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 2 {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			top := dark(img.At(x, y))
			bot := y+1 < bounds.Max.Y && dark(img.At(x, y+1))
			if _, err := io.WriteString(w, qrGlyph(top, bot)); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}
	return nil
}

func qrGlyph(top, bot bool) string {
	switch {
	case top && bot:
		return "█"
	case top:
		return "▀"
	case bot:
		return "▄"
	default:
		return " "
	}
}

func dark(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return int(r)+int(g)+int(b) < 0x18000
}

// qrPNGPath is qr-login.png next to the gotd session file.
func qrPNGPath(sessionPath string) (string, error) {
	dir := filepath.Dir(sessionPath)
	if dir == "" || dir == "." {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		dir = wd
	}
	return filepath.Abs(filepath.Join(dir, "qr-login.png"))
}

// loginPresenter prints the tg:// URL, writes the PNG, and optionally draws glyphs.
type loginPresenter struct {
	out           io.Writer
	pngPath       string
	forceTerminal bool
	isTTY         bool
	termWidth     int
	lookPath      func(string) (string, error)
	run           func(name string, args ...string) error
}

func (p loginPresenter) show(loginURL string, img image.Image, refresh bool) error {
	loginURL = strings.TrimSpace(loginURL)
	if loginURL == "" {
		return fmt.Errorf("пустая ссылка входа")
	}
	if img == nil {
		return fmt.Errorf("пустая картинка QR")
	}
	if refresh {
		if _, err := fmt.Fprintln(p.out, "Код обновлён."); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(p.out, "Ссылка для входа:\n%s\n", loginURL); err != nil {
		return err
	}
	pngPath, err := filepath.Abs(p.pngPath)
	if err != nil {
		return err
	}
	if err := writeQRPNG(pngPath, img); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(p.out, "QR-картинка: %s\n", pngPath); err != nil {
		return err
	}
	p.openInTermux(loginURL, pngPath)
	if showGlyphQR(p.forceTerminal, p.isTTY, p.termWidth, img) {
		if _, err := fmt.Fprintln(p.out, "Символьный QR (в узком терминале он растягивается; надёжнее ссылка или PNG):"); err != nil {
			return err
		}
		return writeQR(p.out, img)
	}
	return nil
}

func (p loginPresenter) openInTermux(loginURL, pngPath string) {
	look := p.lookPath
	if look == nil {
		look = exec.LookPath
	}
	bin, err := look("termux-open")
	if err != nil || bin == "" {
		return
	}
	run := p.run
	if run == nil {
		run = func(name string, args ...string) error {
			return exec.Command(name, args...).Run()
		}
	}
	fmt.Fprintln(p.out, "Пробую открыть ссылку и картинку через termux-open.")
	// Same-phone login: the tg:// URL is an Android intent. The PNG is the fallback scan.
	if err := run(bin, loginURL); err != nil {
		fmt.Fprintln(p.out, "termux-open не открыл ссылку. Откройте QR-картинку вручную.")
	}
	if err := run(bin, pngPath); err != nil {
		fmt.Fprintln(p.out, "termux-open не открыл QR-картинку.")
	}
}

func writeQRPNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	encodeErr := png.Encode(file, img)
	closeErr := file.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Chmod(path, 0o600)
}

func showGlyphQR(force, isTTY bool, cols int, img image.Image) bool {
	if img == nil {
		return false
	}
	if force {
		return true
	}
	if !isTTY || cols < glyphQRMinCols {
		return false
	}
	return cols >= img.Bounds().Dx()
}

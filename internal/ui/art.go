package ui

import (
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"

	"golang.org/x/term"
)

// Art draws an image on stderr, about 30% of the terminal wide and up to 20
// rows tall. Uses chafa when installed, otherwise falls back to ANSI truecolor
// half-blocks. Does nothing away from a terminal or when the file is missing.
func Art(path string) {
	fd := int(os.Stderr.Fd())
	if !term.IsTerminal(fd) {
		return
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	width := 40
	if w, _, err := term.GetSize(fd); err == nil && w > 0 {
		width = max(w*3/10, 10)
	}
	if chafa, err := exec.LookPath("chafa"); err == nil {
		cmd := exec.Command(chafa, "--size", fmt.Sprintf("%dx20", width), path)
		cmd.Stdout = os.Stderr
		if cmd.Run() == nil {
			return
		}
	}
	_ = renderArt(os.Stderr, path, width, 20)
}

func renderArt(w io.Writer, path string, maxCols, maxRows int) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return err
	}

	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}

	// Each terminal cell is ~2x taller than wide, so 2 vertical pixels per row.
	cols := maxCols
	rows := (srcH * cols) / (srcW * 2)
	if rows > maxRows {
		rows = maxRows
		cols = (srcW * rows * 2) / srcH
	}
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}

	pixH := rows * 2
	for y := 0; y < pixH; y += 2 {
		for x := 0; x < cols; x++ {
			sx := b.Min.X + (x*srcW)/cols
			syTop := b.Min.Y + (y*srcH)/pixH
			syBot := b.Min.Y + ((y+1)*srcH)/pixH

			tr, tg, tb, ta := rgba8(img.At(sx, syTop).RGBA())
			br, bg, bb, ba := rgba8(img.At(sx, syBot).RGBA())

			switch {
			case ta < 128 && ba < 128:
				fmt.Fprint(w, " ")
			case ta >= 128 && ba < 128:
				fmt.Fprintf(w, "\x1b[38;2;%d;%d;%dm▀\x1b[0m", tr, tg, tb)
			case ta < 128 && ba >= 128:
				fmt.Fprintf(w, "\x1b[38;2;%d;%d;%dm▄\x1b[0m", br, bg, bb)
			default:
				fmt.Fprintf(w, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀\x1b[0m", tr, tg, tb, br, bg, bb)
			}
		}
		fmt.Fprintln(w)
	}
	return nil
}

func rgba8(r, g, b, a uint32) (uint8, uint8, uint8, uint8) {
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)
}

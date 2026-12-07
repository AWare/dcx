package ui

import (
	"fmt"
	"os"
	"os/exec"

	"golang.org/x/term"
)

// Art draws an image with chafa on stderr, about 30% of the terminal wide and
// 20 rows tall like the fish functions' artwork. It does nothing away from a
// terminal, without chafa, or when the image is missing: it's decoration.
func Art(image string) {
	fd := int(os.Stderr.Fd())
	if !term.IsTerminal(fd) || !fileExists(image) {
		return
	}
	chafa, err := exec.LookPath("chafa")
	if err != nil {
		return
	}
	width := 40
	if w, _, err := term.GetSize(fd); err == nil && w > 0 {
		width = max(w*3/10, 10)
	}
	cmd := exec.Command(chafa, "--size", fmt.Sprintf("%dx20", width), image)
	cmd.Stdout = os.Stderr
	_ = cmd.Run()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

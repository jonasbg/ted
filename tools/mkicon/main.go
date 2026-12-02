// mkicon renders ted's app icon as PNG files.
//
//	go run ./tools/mkicon -out dir -sizes 16,32,...
package main

import (
	"flag"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jonasbg/ted/internal/icon"
)

func main() {
	out := flag.String("out", ".", "output directory")
	sizes := flag.String("sizes", "16,32,64,128,256,512,1024", "comma separated sizes")
	name := flag.String("name", "icon_%d.png", "file name pattern")
	flag.Parse()
	os.MkdirAll(*out, 0o755)
	for _, s := range strings.Split(*sizes, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			continue
		}
		filename := *name
		if strings.Contains(filename, "%d") {
			filename = fmt.Sprintf(filename, n)
		}
		f, err := os.Create(filepath.Join(*out, filename))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		png.Encode(f, icon.Render(n))
		f.Close()
	}
}

package website

import (
	"embed"
	"io/fs"
)

//go:embed all:public
var files embed.FS

func Assets() (fs.FS, error) {
	return fs.Sub(files, "public")
}

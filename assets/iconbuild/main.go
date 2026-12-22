// Run from assets/iconbuild with go run . to regenerate the Windows resources.
package main

import (
	"github.com/tc-hib/winres"
	"image/png"
	"os"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	src, err := os.Open("../HashQuick.png")
	check(err)
	defer src.Close()
	img, err := png.Decode(src)
	check(err)
	icon, err := winres.NewIconFromResizedImage(img, []int{256, 128, 96, 64, 48, 40, 32, 24, 20, 16})
	check(err)
	ico, err := os.Create("../HashQuick.ico")
	check(err)
	check(icon.SaveICO(ico))
	check(ico.Close())
	var rs winres.ResourceSet
	check(rs.SetIcon(winres.ID(1), icon))
	out, err := os.Create("../../icon_windows_amd64.syso")
	check(err)
	check(rs.WriteObject(out, winres.ArchAMD64))
	check(out.Close())
}

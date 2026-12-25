package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/egoist/mygo/ui"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	must(t, e)
	return b
}

func TestMedia(t *testing.T) {
	ff := os.Getenv("HQ_FFMPEG")
	if ff == "" {
		t.Skip("set HQ_FFMPEG for generated media tests")
	}
	for _, ext := range strings.Fields("jpg jpeg png gif webp mp4 mov m4v avi mkv webm") {
		t.Run(ext, func(t *testing.T) {
			run := func(args ...string) string {
				cmd := exec.Command(ff, append([]string{"-nostdin", "-loglevel", "error", "-xerror"}, args...)...)
				out, e := cmd.CombinedOutput()
				if e != nil {
					t.Fatalf("%v %s %v", e, out, args)
				}
				return string(out)
			}
			dir := t.TempDir()
			p := filepath.Join(dir, "中文 样本."+ext)
			args := []string{"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=10:duration=2"}
			video := !slicesContainsImage(ext)
			if video {
				codec, audio := "libx264", "aac"
				if ext == "webm" {
					codec, audio = "libvpx", "libvorbis"
				}
				if ext == "avi" {
					codec, audio = "mpeg4", "pcm_s16le"
				}
				args = append(args, "-f", "lavfi", "-i", "sine=frequency=400:duration=2", "-c:v", codec, "-c:a", audio, "-threads", "1")
				if ext == "m4v" {
					args = append(args, "-f", "mp4")
				}
			} else if ext != "gif" {
				args = append(args, "-frames:v", "1")
			}
			run(append(args, p)...)
			decode := func(path string) string {
				out := run("-i", path, "-map", "0:v", "-f", "framemd5", "-")
				if !strings.Contains(out, "0,") {
					t.Fatal("no frames")
				}
				if video {
					for _, stream := range []string{"0:a", "0:v"} {
						part := run("-ss", "1", "-i", path, "-map", stream, "-f", "framemd5", "-")
						if !strings.Contains(part, "0,") {
							t.Fatal("empty seek")
						}
						out += part
					}
					out += run("-i", path, "-map", "0:a", "-f", "framemd5", "-")
				}
				return out
			}
			before := readBytes(t, p)
			f, err := openExclusive(p)
			must(t, err)
			edit, err := inspect(f, int64(len(before)), format(p))
			must(t, err)
			must(t, edit.apply(f, false))
			must(t, edit.apply(f, true))
			must(t, f.Close())
			if !bytes.Equal(before, readBytes(t, p)) {
				t.Fatal("rollback mismatch")
			}
			decoded := decode(p)
			r := fileRow{path: p, size: int64(len(before)), checked: true}
			r.process(options{verify: true, move: true, algorithm: "SHA-256"})
			if r.state != "成功" || filepath.Dir(r.path) != filepath.Join(dir, "已处理") {
				t.Fatalf("%+v", r)
			}
			if !bytes.Equal([]byte(decoded), []byte(decode(r.path))) {
				t.Fatal("decoded content differs")
			}
			after := readBytes(t, r.path)
			if r.before == r.after || r.before != fmt.Sprintf("%x", sha256.Sum256(before)) || r.after != fmt.Sprintf("%x", sha256.Sum256(after)) {
				t.Fatal("bad digest")
			}
			r.process(options{})
			if r.state != "成功" || r.before != "" || r.after != "" || bytes.Equal(after, readBytes(t, r.path)) || decode(r.path) != decoded {
				t.Fatalf("fast mode %+v", r)
			}
		})
	}
}
func slicesContainsImage(ext string) bool {
	return ext == "jpg" || ext == "jpeg" || ext == "png" || ext == "webp" || ext == "gif"
}

func TestList(t *testing.T) {
	a := &app{}
	a.list.Selection = &a.selected
	a.list.Key = func(i int) any { return a.files[i] }
	for _, s := range []string{"A.jpg", "B.jpg", "C.jpg"} {
		a.files = append(a.files, &fileRow{path: s, checked: true})
	}
	tt := ui.NewTester(a.view, 1100, 700)
	tt.Frame()
	tt.ClickAt(20, 72)
	if a.files[0].checked || a.files[1].checked || a.files[2].checked {
		t.Fatal("header off")
	}
	tt.ClickAt(20, 72)
	if !a.files[0].checked || !a.files[1].checked || !a.files[2].checked {
		t.Fatal("header on")
	}
	tt.ClickAt(20, 109)
	if a.files[0].checked || a.selected.Len() != 0 {
		t.Fatal("checkbox changed selection")
	}
	tt.ClickAt(20, 109)
	must(t, tt.Click("B.jpg"))
	if !a.selected.Has(a.files[1]) || !a.files[1].checked {
		t.Fatal("row selection", tt.Texts())
	}
	must(t, tt.Click("移除选中行"))
	if len(a.files) != 2 || a.files[1].path != "C.jpg" || a.selected.Len() != 0 {
		t.Fatal("remove")
	}
	tt.ClickAt(20, 72)
	if a.files[0].checked || a.files[1].checked {
		t.Fatal("uncheck all after removal")
	}
	tt.ClickAt(20, 72)
	if !a.files[0].checked || !a.files[1].checked {
		t.Fatal("select all")
	}
	must(t, tt.Click("A.jpg"))
	tt.Key(0, ui.KeyDelete)
	if len(a.files) != 1 || a.files[0].path != "C.jpg" {
		t.Fatal("Delete")
	}
}

func TestSpaceTogglesHighlightedRows(t *testing.T) {
	first := &fileRow{path: "A.jpg", checked: true}
	second := &fileRow{path: "B.jpg"}
	third := &fileRow{path: "C.jpg"}
	a := &app{files: []*fileRow{first, second, third}}
	a.list.Selection = &a.selected
	a.list.Key = func(i int) any { return a.files[i] }
	tt := ui.NewTester(a.view, 1100, 700)
	tt.Frame()
	must(t, tt.Click("A.jpg"))
	tt.Key(0, ui.KeySpace)
	if first.checked || second.checked || third.checked {
		t.Fatal("space should uncheck the highlighted row")
	}
	tt.Key(0, ui.KeySpace)
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Key(0, ui.KeySpace)
	if first.checked || !second.checked || third.checked || a.selected.Len() != 2 || !a.selected.Has(first) || !a.selected.Has(second) {
		t.Fatal("space should invert only highlighted rows and preserve selection")
	}
	a.loading = true
	tt.Key(0, ui.KeySpace)
	if first.checked || !second.checked || third.checked {
		t.Fatal("space changed rows while busy")
	}
	a.loading = false
	a.selected.Clear()
	tt.Frame()
	tt.Key(0, ui.KeySpace)
	if first.checked || !second.checked || third.checked {
		t.Fatal("space changed rows without a selection")
	}
}

func TestFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "素材.png")
	f, e := os.Create(path)
	must(t, e)
	must(t, png.Encode(f, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	must(t, f.Close())
	orig := readBytes(t, path)
	row := fileRow{path: path, size: int64(len(orig)), checked: true}
	opts := options{verify: true, move: true, algorithm: "MD5"}
	locked, e := openExclusive(path)
	must(t, e)
	row.process(opts)
	must(t, locked.Close())
	if row.state != "跳过" {
		t.Fatal("locked", row)
	}
	must(t, os.Chmod(path, 0444))
	row.process(opts)
	must(t, os.Chmod(path, 0644))
	if row.state != "跳过" || !bytes.Equal(orig, readBytes(t, path)) {
		t.Fatal("readonly", row)
	}
	out := filepath.Join(dir, "已处理")
	must(t, os.WriteFile(out, []byte("blocked"), 0600))
	row.process(opts)
	after := readBytes(t, path)
	if !row.pending || len(row.before) != 32 || row.before == row.after {
		t.Fatal("expected pending", row)
	}
	must(t, os.Remove(out))
	changed := row
	changed.path = filepath.Join(dir, "replacement.png")
	must(t, os.WriteFile(changed.path, after, 0600))
	changed.process(opts)
	if !changed.pending || !bytes.Equal(after, readBytes(t, changed.path)) {
		t.Fatal("moved replacement")
	}
	must(t, os.Mkdir(out, 0755))
	taken := filepath.Join(out, "素材.png")
	must(t, os.WriteFile(taken, orig, 0600))
	row.process(opts)
	if row.state != "成功" || filepath.Base(row.path) != "素材 (1).png" || !bytes.Equal(after, readBytes(t, row.path)) || !bytes.Equal(orig, readBytes(t, taken)) {
		t.Fatal("retry", row)
	}
	row.process(options{verify: true, algorithm: "SHA-1"})
	if len(row.after) != 40 || row.before == row.after {
		t.Fatal("SHA-1", row)
	}
}

func TestMalformed(t *testing.T) {
	dir := t.TempDir()
	for ext := range formats {
		p := filepath.Join(dir, "bad"+ext)
		bad := []byte("not a valid media file")
		must(t, os.WriteFile(p, bad, 0600))
		r := fileRow{path: p, size: int64(len(bad))}
		r.process(options{move: true})
		if r.state != "跳过" || !bytes.Equal(bad, readBytes(t, p)) {
			t.Fatal(r)
		}
	}
}

func TestAppendDirectory(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "子目录"), 0755))
	for _, name := range []string{"已有.JPG", "视频.MP4", "照片.png", "说明.txt", "子目录/忽略.jpg"} {
		must(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	}
	old := &fileRow{path: filepath.Join(dir, "已有.JPG")}
	other := &fileRow{path: filepath.Join(t.TempDir(), "照片.png"), checked: true}
	rows, msg := collectRows([]*fileRow{old, other}, []string{dir})
	if len(rows) != 4 || rows[0] != old || rows[1] != other || old.checked || msg != "" {
		t.Fatal(rows, msg)
	}
	for _, r := range rows[2:] {
		if !r.checked || filepath.Dir(r.path) != dir || format(r.path) == "" {
			t.Fatal(r)
		}
	}
	rows, msg = collectRows(rows, []string{dir})
	if len(rows) != 4 || msg != "" {
		t.Fatal(rows, msg)
	}
	a := &app{files: rows, dir: dir}
	tt := ui.NewTester(a.view, 900, 420)
	tt.Frame()
	for _, label := range []string{"添加目录", "清空", "移除选中行"} {
		if !tt.HasText(label) {
			t.Fatal(tt.Texts())
		}
	}
	if tt.HasText("刷新") || tt.HasText(dir) || tt.HasText("选择目录") {
		t.Fatal(tt.Texts())
	}
	a.selected.Add(old)
	must(t, tt.Click("清空"))
	if len(a.files) != 0 || a.selected.Len() != 0 {
		t.Fatal("list not cleared")
	}
	_, err := os.Stat(old.path)
	must(t, err)
}

func TestMixedDrop(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	nested := filepath.Join(a, "下级.jpg")
	must(t, os.Mkdir(nested, 0755))
	first, second := filepath.Join(a, "同名.jpg"), filepath.Join(b, "同名.jpg")
	video := filepath.Join(t.TempDir(), "视频.mp4")
	for _, p := range []string{first, second, video, filepath.Join(nested, "忽略.png"), filepath.Join(b, "说明.txt")} {
		must(t, os.WriteFile(p, nil, 0600))
	}
	old := &fileRow{path: first}
	rows, msg := collectRows([]*fileRow{old}, []string{a, video, b, b, second})
	if len(rows) != 3 || rows[0] != old || old.checked || rows[1].path != video || rows[2].path != second || !rows[1].checked || !rows[2].checked || msg != "" {
		t.Fatal(rows, msg)
	}
}

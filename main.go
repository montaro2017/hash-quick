package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type app struct {
	win          *mygo.Window
	dir, message string
	files        []*fileRow
	selected     ui.Selection[*fileRow]
	list         ui.ListState
	opts         options
	loading      bool
	stop         context.CancelFunc
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	a := &app{dir: filepath.Dir(exe), opts: options{verify: true, algorithm: "MD5"}}
	a.list.Selection = &a.selected
	a.list.Key = func(i int) any { return a.files[i] }
	a.list.SelectionColor = ui.Hex("#d7eaff")
	a.list.SelectionTextColor = ui.Hex("#102941")
	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{Title: "HashQuick", Width: 1100, Height: 700, MinWidth: 900, MinHeight: 420, Content: ui.View(a.view)})
		a.load(nil, a.dir, true)
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func (a *app) busy() bool { return a.loading || a.stop != nil }

type pickMode int

const (
	pickFiles pickMode = iota
	appendDirectory
)

func (a *app) pick(mode pickMode) {
	directory := mode != pickFiles
	if a.busy() {
		return
	}
	a.loading = true
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Directory: directory, Multiple: !directory, DefaultPath: a.dir})
		a.win.Update(func() {
			a.loading = false
			if err != nil {
				a.message = err.Error()
				return
			}
			if len(paths) == 0 {
				return
			}
			switch mode {
			case appendDirectory:
				a.load(nil, paths[0], false)
			default:
				a.load(paths, "", false)
			}
		})
	}()
}

func (a *app) load(paths []string, dir string, refresh bool) {
	if a.busy() {
		return
	}
	a.loading = true

	current := slices.Clone(a.files)
	go func() {
		rows, seen, sizes, message := collectRows(current, paths, dir, refresh)
		a.win.Update(func() {
			for r, size := range sizes {
				r.size = size
			}
			for _, r := range current {
				if !seen[strings.ToLower(filepath.Clean(r.path))] {
					a.selected.Remove(r)
				}
			}
			a.files = rows
			a.message = message
			a.loading = false
		})
	}()
}

func collectRows(current []*fileRow, paths []string, dir string, refresh bool) ([]*fileRow, map[string]bool, map[*fileRow]int64, string) {
	var rows []*fileRow
	seen := map[string]bool{}
	key := func(path string) string { return strings.ToLower(filepath.Clean(path)) }
	var message string
	sizes := make(map[*fileRow]int64)
	for _, r := range current {
		if refresh {
			st, err := os.Lstat(r.path)
			if os.IsNotExist(err) || (err == nil && !st.Mode().IsRegular()) {
				continue
			}
			if err == nil {
				sizes[r] = st.Size()
			}
		}
		seen[key(r.path)] = true
		rows = append(rows, r)
	}
	addFile := func(path string, info os.FileInfo) {
		if format(path) == "" || seen[key(path)] || !info.Mode().IsRegular() {
			return
		}
		rows = append(rows, &fileRow{path: path, size: info.Size(), state: "等待", checked: true})
		seen[key(path)] = true
	}

	if dir != "" {
		paths = append(paths, dir)
	}
	scanned := make(map[string]bool)
	for _, input := range paths {
		path, err := filepath.Abs(input)
		if err != nil {
			message = err.Error()
			continue
		}
		if seen[key(path)] || scanned[key(path)] {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil {
			message = err.Error()
			continue
		}
		if !info.IsDir() {
			addFile(path, info)
			continue
		}
		scanned[key(path)] = true
		entries, err := os.ReadDir(path)
		if err != nil {
			message = err.Error()
		}
		// Only explicit inputs can expand into a directory listing.
		for _, entry := range entries {
			if !entry.Type().IsRegular() || format(entry.Name()) == "" {
				continue
			}
			child := filepath.Join(path, entry.Name())
			if st, err := os.Lstat(child); err == nil {
				addFile(child, st)
			}
		}
	}
	if len(scanned) > 0 && !refresh && message == "" {
		message = fmt.Sprintf("已添加 %d 个文件", len(rows)-len(current))
	}
	return rows, seen, sizes, message
}

func (a *app) remove() {
	if a.busy() {
		return
	}
	a.files = slices.DeleteFunc(a.files, a.selected.Has)
	a.selected.Clear()
}
func (a *app) check(mode int) {
	for _, r := range a.files {
		r.checked = mode == 1 || mode < 0 && !r.checked
	}
}
func (a *app) start() {
	if a.busy() {
		return
	}
	var tasks []*fileRow
	for _, r := range a.files {
		if r.checked {
			tasks = append(tasks, r)
		}
	}
	if len(tasks) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.stop = cancel
	opts := a.opts
	a.message = "正在处理…"
	go func() {
		defer cancel()
		start := time.Now()
		ok, fail, skip := 0, 0, 0
		last := start
		type result struct {
			row   *fileRow
			value fileRow
		}
		var batch []result
		flush := func(final bool) {
			changes := batch
			batch = nil
			msg := fmt.Sprintf("%d/%d   成功 %d   失败 %d   跳过 %d   %.1f 秒", ok+fail+skip, len(tasks), ok, fail, skip, time.Since(start).Seconds())
			if final && ctx.Err() != nil {
				msg = "已停止  " + msg
			}
			a.win.Update(func() {
				for _, change := range changes {
					*change.row = change.value
				}
				a.message = msg
				if final {
					a.stop = nil
				}
			})
		}
		for _, r := range tasks {
			if ctx.Err() != nil {
				break
			}
			v := *r
			v.process(opts)
			switch v.state {
			case "成功":
				ok++
			case "跳过":
				skip++
			default:
				fail++
			}
			batch = append(batch, result{r, v})
			if time.Since(last) > 80*time.Millisecond {
				flush(false)
				last = time.Now()
			}
		}
		flush(true)
	}()
}

func sizeLabel(n int64) string {
	x := float64(n)
	for _, unit := range []string{"B", "KB", "MB", "GB", "TB"} {
		if x < 1024 || unit == "TB" {
			if unit == "B" {
				return fmt.Sprintf("%d B", n)
			}
			return fmt.Sprintf("%.2f %s", x, unit)
		}
		x /= 1024
	}
	return ""
}

func (a *app) line(c *ui.Context, r *fileRow, count int) {
	t := c.Theme()
	row := ui.Row(c).Height(37).AlignItems(ui.Center).BorderColor(t.Border).BorderWidth(0, 0, 1, 0).PaddingX(12).Gap(10)
	if r == nil {
		row.Background(t.Background).Shrink(0)
	}
	row.Children(func() {
		cell := func(label, tip string, width float32) ui.Element {
			if label == "" {
				label = "—"
			}
			el := ui.Text(c, label).SingleLine().MinWidth(0)
			if width > 0 {
				el = el.Width(width).Shrink(0)
			} else {
				el = el.Basis(0).Grow(-width)
			}
			if tip != "" {
				el = el.Tooltip(tip)
			}
			if r == nil {
				el = el.Bold()
			}
			return el
		}
		if r == nil {
			state := ui.CheckOff
			if count > 0 {
				state = ui.CheckMixed
				if count == len(a.files) {
					state = ui.CheckOn
				}
			}
			if ui.CheckboxState(c, &state, "").Width(26).Disabled(a.busy() || len(a.files) == 0).Changed() {
				if count < len(a.files) {
					a.check(1)
				} else {
					a.check(0)
				}
			}
			cell("文件名", "", -1.4)
			cell("大小", "", 94)
			cell("处理前哈希值", "", -1)
			cell("处理后哈希值", "", -1)
			cell("状态", "", 105)
			return
		}
		ui.Checkbox(c, &r.checked, "").Width(26).Disabled(a.busy())
		cell(filepath.Base(r.path), r.path, -1.4)
		cell(sizeLabel(r.size), "", 94)
		for _, sum := range []string{r.before, r.after} {
			el := cell(sum, sum, -1)
			if sum != "" {
				el.ContextMenu(func(m *ui.Menu) {
					if m.Item("复制哈希值").Chosen() {
						mygo.Clipboard.WriteText(sum)
					}
				})
			}
		}
		status := r.state
		if !r.checked && status == "等待" {
			status = "—"
		}
		cell(status, r.detail, 105)
	})
}

func (a *app) view(c *ui.Context) {
	busy := a.busy()
	root := ui.Column(c).Fill()
	if paths := root.DroppedFiles(); len(paths) > 0 && !busy {
		a.load(slices.Clone(paths), "", false)
	}
	root.Children(func() {
		ui.Row(c).Height(54).PaddingX(12).Gap(8).AlignItems(ui.Center).Children(func() {
			button := func(name string, disabled bool) bool { return ui.Button(c, name).Disabled(busy || disabled).Clicked() }
			if button("添加文件", false) {
				a.pick(pickFiles)
			}
			if button("添加目录", false) {
				a.pick(appendDirectory)
			}
			if button("移除选中行", a.selected.Len() == 0) {
				a.remove()
			}
			empty := len(a.files) == 0
			if button("清空", empty) {
				a.files = nil
				a.selected.Clear()
				a.message = ""
				empty = true
			}
			if button("全选", empty) {
				a.check(1)
			}
			if button("反选", empty) {
				a.check(-1)
			}
			if button("取消全选", empty) {
				a.check(0)
			}
			if button("刷新", false) {
				a.load(nil, a.dir, true)
			}
		})
		n := 0
		for _, r := range a.files {
			if r.checked {
				n++
			}
		}
		a.line(c, nil, n)
		if len(a.files) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				title := "拖入图片、视频或目录"
				if a.loading {
					title = "正在读取文件…"
				}
				ui.Text(c, title).FontSize(17).Bold()
				ui.Text(c, "仅扫描当前目录，不包含子文件夹").TextColor(c.Theme().TextMuted)
			})
		} else {
			list := ui.List(c, &a.list, len(a.files), func(i int) { a.line(c, a.files[i], 0) }).Grow(1).Basis(0)
			if !a.busy() && list.Shortcut(0, ui.KeyDelete) {
				a.remove()
			}
		}
		ui.Row(c).Height(30).AlignItems(ui.Center).Gap(12).PaddingX(14).Children(func() {
			ui.Text(c, "处理将直接修改原件，不保留副本。请先备份重要文件。").FontSize(12).TextColor(c.Theme().TextMuted)
			ui.Text(c, a.message).Grow(1).SingleLine().Tooltip(a.message).FontSize(12)
		})
		ui.Row(c).Height(60).BorderColor(c.Theme().Border).BorderWidth(1, 0, 0, 0).PaddingX(14).Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, "已勾选 %d / %d", n, len(a.files)).Grow(1)
			ui.Checkbox(c, &a.opts.verify, "计算哈希值").Disabled(busy)
			if a.opts.verify {
				ui.Select(c, &a.opts.algorithm, []string{"MD5", "SHA-1", "SHA-256"}).Disabled(busy)
			}
			ui.Checkbox(c, &a.opts.move, "移动处理后的文件").Disabled(busy)
			if a.stop != nil {
				if ui.Button(c, "停止处理").Width(112).Clicked() {
					a.stop()
				}
			} else if ui.PrimaryButton(c, "处理").Width(112).Height(38).Disabled(n == 0 || busy).Clicked() {
				a.start()
			}
		})
	})
}

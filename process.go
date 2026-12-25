package main

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type fileRow struct {
	path, before, after, state, detail string
	size                               int64
	checked, pending                   bool
	modified                           os.FileInfo
}
type options struct {
	verify, move bool
	algorithm    string
}

func digest(f *os.File, algorithm string) (string, error) {
	var h hash.Hash
	switch algorithm {
	case "MD5":
		h = md5.New()
	case "SHA-1":
		h = sha1.New()
	default:
		h = sha256.New()
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (r *fileRow) process(o options) {
	if r.pending {
		if !o.move {
			r.state = "待移动"
			return
		}
	} else {
		kind := format(r.path)
		if !verified(kind) {
			r.state = "跳过"
			r.detail = kind + " 尚未通过样本测试，写入已禁用"
			return
		}
		if err := r.modify(o); err != nil {
			if r.state != "跳过" {
				r.state = "失败"
			}
			r.detail = err.Error()
			return
		}

	}
	if o.move {
		now, statErr := os.Lstat(r.path)
		if statErr != nil || r.modified == nil || !os.SameFile(now, r.modified) || now.Size() != r.modified.Size() || !now.ModTime().Equal(r.modified.ModTime()) {
			r.pending = true
			r.state = "待移动"
			r.detail = "原文件已变化或不可访问，已停止移动"
			return
		}
		dst, err := moveFile(r.path)
		if err != nil {
			r.pending = true
			r.state = "待移动"
			r.detail = err.Error()
			return
		}
		r.path = dst
		r.pending = false
	}
	r.state = "成功"
	r.modified = nil
	r.detail = ""
	r.checked = false
}

func (r *fileRow) modify(o options) (err error) {
	r.state = "跳过"
	r.before = ""
	r.after = ""
	if !verified(format(r.path)) {
		return errors.New("写入已禁用")
	}
	info, err := os.Lstat(r.path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0222 == 0 {
		return errors.New("只读或非常规文件")
	}
	f, err := openExclusive(r.path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || current.Size() != r.size {
		return errors.New("文件已变化，请移除该行后重新添加")
	}
	p, err := inspect(f, current.Size(), format(r.path))
	if err != nil {
		return err
	}
	r.state = "处理中"
	if o.verify {
		r.before, err = digest(f, o.algorithm)
		if err != nil {
			return err
		}
	}
	if err = p.apply(f, false); err == nil && o.verify {
		r.after, err = digest(f, o.algorithm)
		if err == nil && r.before == r.after {
			err = errors.New("哈希未变化")
		}
	}
	if err != nil {
		if rollback := p.apply(f, true); rollback != nil {
			return fmt.Errorf("%v，回滚失败，请检查原文件：%w", err, rollback)
		}
		return err
	}
	r.size = p.offset + int64(len(p.data))
	r.modified, err = f.Stat()
	if err != nil {
		return errors.Join(err, p.apply(f, true))
	}
	return nil
}

func moveFile(src string) (string, error) {
	info, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", invalid
	}
	dir := filepath.Join(filepath.Dir(src), "已处理")
	if err = os.Mkdir(dir, 0755); err != nil && !os.IsExist(err) {
		return "", err
	}
	out, err := os.Lstat(dir)
	if err != nil || !out.IsDir() || out.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("目标目录不可用")
	}
	name := filepath.Base(src)
	ext := filepath.Ext(name)
	for i := 0; ; i++ {
		base := name
		if i > 0 {
			base = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		dst := filepath.Join(dir, base)
		err = renameNew(src, dst)
		if errors.Is(err, syscall.EXDEV) || crossDevice(err) {
			err = copyVerified(src, dst, info)
		}
		if os.IsExist(err) || errors.Is(err, os.ErrExist) {
			continue
		}
		return dst, err
	}
}

func copyVerified(src, dst string, info os.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		out.Close()
		if !keep {
			os.Remove(dst)
		}
	}()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, sum), in)
	if err != nil {
		return err
	}
	if err = out.Sync(); err != nil {
		return err
	}
	got, err := digest(out, "SHA-256")
	if err != nil || n != info.Size() || got != fmt.Sprintf("%x", sum.Sum(nil)) {
		return errors.New("复制校验失败")
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = in.Close(); err != nil {
		return err
	}
	now, err := os.Lstat(src)
	if err != nil || !os.SameFile(now, info) || now.Size() != n || !now.ModTime().Equal(info.ModTime()) {
		return errors.New("复制过程中源文件变化")
	}
	if err = os.Remove(src); err != nil {
		return err
	}
	keep = true
	return nil
}

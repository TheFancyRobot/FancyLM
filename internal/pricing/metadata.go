package pricing

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var repoID = regexp.MustCompile(`^[\w-][\w.-]*/[\w-][\w.-]*$`)

// BaseModel reads a single declared Hugging Face parent. Never construct
// outbound requests from model paths, IDs or untrusted metadata.
func BaseModel(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	dir := path
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return ""
		}
		dir = filepath.Dir(path)
		if strings.HasSuffix(strings.ToLower(path), ".gguf") {
			f, err := os.Open(path)
			if err != nil {
				return ""
			}
			base, declared := ggufBase(bufio.NewReader(io.LimitReader(f, 1<<20)))
			f.Close()
			if declared {
				return base
			}
		}
	}
	card := filepath.Join(dir, "README.md")
	if st, err := os.Stat(card); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(card)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return ""
	}
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return ""
	}
	header, _, ok := bytes.Cut(data[4:], []byte("\n---"))
	if !ok {
		return ""
	}
	var metadata struct {
		Base     yaml.Node `yaml:"base_model"`
		Relation string    `yaml:"base_model_relation"`
	}
	if yaml.Unmarshal(header, &metadata) != nil || metadata.Relation == "merge" {
		return ""
	}
	node := &metadata.Base
	if node.Kind == yaml.SequenceNode && len(node.Content) == 1 {
		node = node.Content[0]
	}
	if node.Kind == yaml.ScalarNode && repoID.MatchString(node.Value) {
		return node.Value
	}
	return ""
}

// Only scan bounded little-endian GGUF v2/v3 metadata. Stop before tokenizer
// tables and tensor data. A merge cannot be priced as its first parent.
func ggufBase(r io.Reader) (string, bool) {
	read := func(v any) bool { return binary.Read(r, binary.LittleEndian, v) == nil }
	var header struct {
		Magic           [4]byte
		Version         uint32
		Tensors, Fields uint64
	}
	if !read(&header) || string(header.Magic[:]) != "GGUF" || header.Version < 2 || header.Version > 3 {
		return "", false
	}
	str := func() string {
		var size uint64
		if !read(&size) || size > 1024 {
			return ""
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(r, b); err != nil {
			return ""
		}
		return string(b)
	}
	var count uint32
	var repo string
	for range min(header.Fields, 4096) {
		key := str()
		var kind uint32
		if key == "" || strings.HasPrefix(key, "tokenizer.") || !read(&kind) {
			break
		}
		switch {
		case key == "general.base_model.count":
			if kind != 4 || !read(&count) || count != 1 {
				return "", true
			}
		case key == "general.base_model.0.repo_url":
			if kind != 8 {
				return "", true
			}
			raw, ok := strings.CutPrefix(str(), "https://huggingface.co/")
			repo = strings.TrimSuffix(raw, "/")
			if !ok || !repoID.MatchString(repo) {
				return "", true
			}
		default:
			if !skipValue(r, kind) {
				return "", false
			}
		}
		if count == 1 && repo != "" {
			return repo, true
		}
	}
	return "", false
}

func skipValue(r io.Reader, kind uint32) bool {
	widths := [...]int64{1, 1, 2, 2, 4, 4, 4, 1, 0, 0, 8, 8, 8}
	var n uint64
	switch kind {
	case 8: // string
		if binary.Read(r, binary.LittleEndian, &n) != nil || n > 1<<20 {
			return false
		}
	case 9: // array
		var element uint32
		if binary.Read(r, binary.LittleEndian, &element) != nil || element == 9 || binary.Read(r, binary.LittleEndian, &n) != nil || n > 4096 {
			return false
		}
		for range n {
			if !skipValue(r, element) {
				return false
			}
		}
		return true
	default:
		if kind >= uint32(len(widths)) {
			return false
		}
		n = uint64(widths[kind])
	}
	_, err := io.CopyN(io.Discard, r, int64(n))
	return err == nil
}

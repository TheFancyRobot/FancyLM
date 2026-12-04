package modellibrary

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLibrary_ScanRoots(t *testing.T) {
	root := t.TempDir()
	checkpoint := filepath.Join(root, "checkpoint")
	require.NoError(t, os.Mkdir(checkpoint, 0755))
	for _, file := range []string{"chat-00001-of-00002.gguf", "chat-00002-of-00002.gguf", "mmproj-chat.gguf", "ggml-vocab-test.gguf", "checkpoint/config.json", "checkpoint/model.safetensors"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, file), nil, 0644))
	}
	lib, err := Scan(t.Context(), []Directory{{root, "llama.cpp"}, {root, "vllm"}, {root, "llama.cpp"}, {checkpoint, "vllm"}})
	require.NoError(t, err)
	require.Len(t, lib.Directories, 3)
	require.Equal(t, []Model{{filepath.Join(root, "chat-00001-of-00002.gguf"), "llama.cpp"}, {checkpoint, "vllm"}}, lib.Models)
	_, err = Scan(t.Context(), []Directory{{"relative", "llama.cpp"}})
	require.Error(t, err)
	_, err = Scan(t.Context(), []Directory{{filepath.Join(root, "missing"), "llama.cpp"}})
	require.Error(t, err)
}

func TestLibrary_FileLinks(t *testing.T) {
	root := t.TempDir()
	blob := filepath.Join(root, "blob")
	require.NoError(t, os.WriteFile(blob, nil, 0644))
	first := filepath.Join(root, "a.gguf")
	if err := os.Symlink(blob, first); err != nil {
		t.Skipf("file symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Symlink(blob, filepath.Join(root, "b.gguf")))
	require.NoError(t, os.Symlink(root, filepath.Join(root, "loop")))
	lib, err := Scan(t.Context(), []Directory{{root, "llama.cpp"}})
	require.NoError(t, err)
	require.Equal(t, []Model{{first, "llama.cpp"}}, lib.Models)
}

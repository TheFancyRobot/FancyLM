package placement

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlacement_CUDAPIDNamespaces(t *testing.T) {
	cards := []string{"pci:0000:02:00.0"}
	localPIDs := []string{"1", "2", "3"}
	initial := cudaProcesses("2, 00000000:02:00.0, 112")
	confirmed := cudaProcesses("2, 00000000:02:00.0, 114")
	collision := cudaProcesses("2, 00000000:02:00.0, [N/A]")
	require.Equal(t, 114, cudaNamespaceMemory(initial, confirmed, nil, localPIDs, cards, cards)[cards[0]])
	require.Empty(t, cudaNamespaceMemory(initial, confirmed, collision, localPIDs, cards, cards))
	require.Empty(t, cudaNamespaceMemory(initial, confirmed, nil, localPIDs, nil, cards))
	require.Empty(t, cudaNamespaceMemory(initial, nil, nil, localPIDs, cards, cards))
}

func TestPlacement_CUDANativeWrapper(t *testing.T) {
	parents := map[int32]int32{30: 20, 20: 10, 10: 1, 70: 60, 60: 1}
	parent := func(pid int32) (int32, error) { return parents[pid], nil }
	require.True(t, cudaWorkerDescendant(30, 10, parent))
	require.False(t, cudaWorkerDescendant(70, 10, parent))
}

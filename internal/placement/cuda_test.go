package placement

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlacement_CUDAPIDNamespaces(t *testing.T) {
	cards := []string{"pci:0000:02:00.0"}
	const dockerTop = "PID\n7001\n7002\n"
	const namespace = "1 2 3"
	const hostRows = "7002, 00000000:02:00.0, 114\n3, 00000000:02:00.0, 900"
	const localRows = "2, 00000000:02:00.0, 112"
	require.Equal(t, 114, cudaContainerMemory(hostRows, dockerTop, namespace, cards)[cards[0]])
	require.Equal(t, 112, cudaContainerMemory(localRows, dockerTop, namespace, cards)[cards[0]])
	require.Empty(t, cudaContainerMemory(hostRows, "", namespace, cards))
	require.Empty(t, cudaContainerMemory(hostRows, "PID\n8001\n8002\n", namespace, cards))
	const collision = "2, 00000000:02:00.0, 900\n3, 00000000:02:00.0, [N/A]"
	require.Empty(t, cudaContainerMemory(collision, "PID\n3\n7002\n", namespace, cards))
}

func TestPlacement_CUDANativeWrapper(t *testing.T) {
	parents := map[int32]int32{30: 20, 20: 10, 10: 1, 70: 60, 60: 1}
	parent := func(pid int32) (int32, error) { return parents[pid], nil }
	require.True(t, cudaWorkerDescendant(30, 10, parent))
	require.False(t, cudaWorkerDescendant(70, 10, parent))
}

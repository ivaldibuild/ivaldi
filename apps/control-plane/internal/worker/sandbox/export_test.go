//go:build local

package sandbox

// DropTransport interrupts the underlying SSH connection without cancelling
// the Session or disturbing its detached processes.
func (m *Machine) DropTransport() {
	m.mu.Lock()
	client := m.client
	m.mu.Unlock()
	_ = client.Close()
}

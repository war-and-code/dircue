package resolution

// AdapterFile is a bounded, selected-source observation. Only complete
// inputs carry data. Adapters must not reopen a path on the host.
type AdapterFile struct {
	Path, SHA256, Status string
	Data                 []byte
}

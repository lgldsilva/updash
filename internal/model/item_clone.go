package model

// Clone returns a deep copy of it: the Paths, Details and Preserved slices are
// copied, so changing the clone never changes the original (the scan result).
func (it *Item) Clone() *Item {
	cp := *it
	cp.Paths = cloneStrings(it.Paths)
	cp.Details = cloneStrings(it.Details)
	if it.Preserved != nil {
		cp.Preserved = make([]Preserved, len(it.Preserved))
		copy(cp.Preserved, it.Preserved)
	}
	return &cp
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

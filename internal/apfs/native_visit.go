package apfs

// VisitIDs exposes the complete native ID sequence without disclosing mutable kernel pages.
func (c *NativeChanges) VisitIDs(visit func(uint64) error) error {
	for _, block := range c.blocks {
		for _, id := range block {
			if err := visit(id); err != nil {
				return err
			}
		}
	}
	return nil
}

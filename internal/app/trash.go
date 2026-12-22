package app

import "fmt"

// The trash: a deleted app or database stays restorable for the
// project's TrashDays (server/trash.go).

// DefaultTrashDays is how long the trash keeps things when the project
// sets nothing.
const DefaultTrashDays = 7

// MaxTrashDays is the longest a project may keep them.
const MaxTrashDays = 90

func validTrashDays(d *int) error {
	if d != nil && (*d < 0 || *d > MaxTrashDays) {
		return fmt.Errorf("trash_days must be 0-%d (0: deleted at once)", MaxTrashDays)
	}
	return nil
}

// KeepsTrash is how many days the project keeps deleted apps and
// databases (0: none, deleted at once).
func (p *Project) KeepsTrash() int {
	if p == nil || p.TrashDays == nil {
		return DefaultTrashDays
	}
	return *p.TrashDays
}

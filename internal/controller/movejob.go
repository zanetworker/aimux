package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/zanetworker/aimux/internal/parts"
)

// MoveJob moves a service's job from a name it had before (from) to its name now (to, label): the file under the
// new name holds what the old one held with the new label, the old job is stopped, the new one started, and the
// old file removed once the new job answers. Nothing is done when there is no job under the old name, or there
// is one under the new name already: the new one is never written over. moved says whether the job was moved.
//
// When the new job does not answer within wait, it is stopped and its file removed, and the old job is started
// again from its file, which was kept: the service is left as it was, and the error says so.
func MoveJob(ctx context.Context, from, to PartJob, label string, probe StatusProbe, wait time.Duration) (moved bool, err error) {
	old, err := from.Read()
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the job under its old name: %w", err)
	}
	if _, err := to.Read(); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read the job under its new name: %w", err)
	}
	renamed, err := parts.SetJobLabel(old, label)
	if err != nil {
		return false, err
	}
	if err := to.Write(renamed); err != nil {
		return false, fmt.Errorf("write the job under %s: %w", label, err)
	}
	// Both names would run the same program on the same port: the old one stops before the new one starts.
	if err := from.Stop(); err != nil {
		_ = to.Remove()
		return false, fmt.Errorf("stop the job under its old name: %w", err)
	}
	since := time.Now()
	cause := to.Reload()
	if cause == nil {
		cause = waitUpgraded(ctx, UpgradeService{Name: probe.Name, Probe: probe}, since, "", wait)
	}
	if cause == nil {
		if err := from.Remove(); err != nil {
			return true, fmt.Errorf("the job runs under %s; removing the file under its old name failed: %w", label, err)
		}
		return true, nil
	}
	// Put things back as they were, in their own time even after an interrupt.
	back, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait+statusProbeLimit)
	defer cancel()
	_ = to.Stop()
	_ = to.Remove()
	if err := from.Reload(); err != nil {
		return false, fmt.Errorf("under %s it did not come up (%w); starting it again under its old name failed: %v", label, cause, err)
	}
	if err := waitUpgraded(back, UpgradeService{Name: probe.Name, Probe: probe}, time.Now(), "", wait); err != nil {
		return false, fmt.Errorf("under %s it did not come up (%w); under its old name it does not answer either: %v", label, cause, err)
	}
	return false, fmt.Errorf("under %s it did not come up, so it runs under its old name again: %w", label, cause)
}

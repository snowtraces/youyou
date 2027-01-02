//go:build !windows

package backend

import (
	"context"

	"github.com/snowtraces/youyou/internal/cua/policy"
)

type unsupportedBackend struct{}

// New returns a stub backend on non-Windows platforms.
func New(_ *policy.Gate) Backend { return unsupportedBackend{} }

func (unsupportedBackend) ListWindows(context.Context, WindowFilter) ([]WindowInfo, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) InspectTree(context.Context, string, uint64, TreeOptions) (*UITreeSnapshot, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) Screenshot(context.Context, string, CaptureOptions) (*CaptureResult, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) InvokeElement(context.Context, ElementActionRequest) (*ActionResult, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) Click(context.Context, ClickRequest) (*ActionResult, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) TypeText(context.Context, TypeTextRequest) (*ActionResult, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) KeyCombo(context.Context, KeyComboRequest) (*ActionResult, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) Scroll(context.Context, ScrollRequest) (*ActionResult, error) {
	return nil, ErrPlatformUnsupported
}
func (unsupportedBackend) ActivateWindow(context.Context, string, uint64) (*ActionResult, error) {
	return nil, ErrPlatformUnsupported
}

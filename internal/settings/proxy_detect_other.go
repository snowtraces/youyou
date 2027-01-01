//go:build !windows

package settings

import "github.com/snowtraces/youyou/pkg/types"

func detectSystemProxies() []types.DetectedProxy {
	return nil
}

func detectProcessProxies() []types.DetectedProxy {
	return nil
}

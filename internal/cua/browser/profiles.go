package browser

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// BrowserProfile describes a detected local Chromium browser executable and its
// daily user-data-dir path.
type BrowserProfile struct {
	Name       string `json:"name"` // "chrome" or "edge"
	Executable string `json:"executable"`
	UserData   string `json:"user_data"`
	Exists     bool   `json:"exists"`
}

// DetectLocalBrowsers discovers installed Chrome and Edge binaries along with
// their default daily user profile directories.
func DetectLocalBrowsers() []BrowserProfile {
	var out []BrowserProfile
	if runtime.GOOS == "windows" {
		localApp := os.Getenv("LOCALAPPDATA")
		prog := os.Getenv("ProgramFiles")
		prog86 := os.Getenv("ProgramFiles(x86)")

		candidates := []struct {
			name string
			exes []string
			data string
		}{
			{
				name: "edge",
				exes: []string{
					filepath.Join(prog86, "Microsoft", "Edge", "Application", "msedge.exe"),
					filepath.Join(prog, "Microsoft", "Edge", "Application", "msedge.exe"),
				},
				data: filepath.Join(localApp, "Microsoft", "Edge", "User Data"),
			},
			{
				name: "chrome",
				exes: []string{
					filepath.Join(prog, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(prog86, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(localApp, "Google", "Chrome", "Application", "chrome.exe"),
				},
				data: filepath.Join(localApp, "Google", "Chrome", "User Data"),
			},
		}
		for _, c := range candidates {
			for _, exe := range c.exes {
				if exe != "" && fileExists(exe) {
					out = append(out, BrowserProfile{
						Name:       c.name,
						Executable: exe,
						UserData:   c.data,
						Exists:     dirExists(c.data),
					})
					break
				}
			}
		}
		return out
	}

	home, _ := os.UserHomeDir()
	for _, c := range []struct {
		name string
		exes []string
		data string
	}{
		{
			name: "chrome",
			exes: []string{"/usr/bin/google-chrome", "/usr/bin/chromium", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
			data: filepath.Join(home, ".config", "google-chrome"),
		},
		{
			name: "edge",
			exes: []string{"/usr/bin/microsoft-edge", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
			data: filepath.Join(home, ".config", "microsoft-edge"),
		},
	} {
		for _, exe := range c.exes {
			if fileExists(exe) {
				out = append(out, BrowserProfile{
					Name:       c.name,
					Executable: exe,
					UserData:   c.data,
					Exists:     dirExists(c.data),
				})
				break
			}
		}
	}
	return out
}

func resolveBrowserExecutable(opts LaunchOptions) (exe string, userData string, err error) {
	if p := strings.TrimSpace(opts.ExecutablePath); p != "" {
		if !fileExists(p) {
			return "", "", fmt.Errorf("%w: %s", ErrBrowserNotFound, p)
		}
		return p, strings.TrimSpace(opts.ProfileDir), nil
	}
	want := strings.ToLower(strings.TrimSpace(opts.Browser))
	found := DetectLocalBrowsers()
	for _, b := range found {
		if want == "" || b.Name == want {
			data := strings.TrimSpace(opts.ProfileDir)
			if data == "" && opts.UseDailyProfile {
				data = b.UserData
			}
			return b.Executable, data, nil
		}
	}
	return "", "", ErrBrowserNotFound
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

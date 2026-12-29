package junk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/trash"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

const day = 24 * time.Hour

// The only commands detectors can propose. KnownCommand checks plan actions
// against this list before they run, so an edited plan file can't run
// anything else.
var (
	cmdGoCleanCache    = []string{"go", "clean", "-cache"}
	cmdGoCleanModcache = []string{"go", "clean", "-modcache"}
	cmdBrewCleanup     = []string{"brew", "cleanup", "--prune=all"}
	cmdSimctlDelete    = []string{"xcrun", "simctl", "delete", "unavailable"}
	// --all matches what `docker system df` counts as reclaimable: every
	// unused image and all build cache, not only dangling ones.
	cmdDockerPrune = []string{"docker", "system", "prune", "--all", "--force"}
	// cmdDockerPruneV05 is what 0.5 wrote; plans saved by it stay valid.
	cmdDockerPruneV05 = []string{"docker", "system", "prune", "--force"}
	cmdCondaClean     = []string{"conda", "clean", "--all", "--yes"}
	// CmdWSLShutdown stops WSL so its virtual disks can be compacted.
	CmdWSLShutdown = []string{"wsl", "--shutdown"}
	// CmdDockerDesktopStop quits Docker Desktop (closing its window only hides
	// it) so its virtual disks are released for compacting.
	CmdDockerDesktopStop = []string{"docker", "desktop", "stop", "--timeout", "180"}
	knownCommands        = [][]string{cmdGoCleanCache, cmdGoCleanModcache, cmdBrewCleanup, cmdSimctlDelete, cmdDockerPrune,
		cmdDockerPruneV05, cmdCondaClean, CmdWSLShutdown, CmdDockerDesktopStop}
)

// KnownCommand reports whether argv is exactly one of the built-in commands.
func KnownCommand(argv []string) bool {
	for _, k := range knownCommands {
		if slices.Equal(k, argv) {
			return true
		}
	}
	return false
}

var registry = []Detector{
	{
		ID: "temp", Name: "Temporary files", Category: "temp",
		Description: "Files in your temp directory untouched for over a day. Claude Code's folders are left to claude-scratchpad.",
		Find: func(c *Context) ([]Finding, error) {
			return tempFinding(c), nil
		},
	},
	{
		ID: "claude-sessions", Name: "Claude Code transcripts", Category: "app",
		Description: "Claude Code session transcripts for projects with no new session in 30 days " +
			"(idle_days.claude-sessions). Protected by default: name it, as in `clean claude-sessions`, " +
			"or use --include claude-sessions.",
		Find: claudeSessions,
	},
	{
		ID: "claude-scratchpad", Name: "Claude Code scratchpad", Category: "temp",
		Description: "Claude Code session scratchpads and task output untouched for 5 days " +
			"(idle_days.claude-scratchpad); each session's folder goes whole or stays whole. Protected by " +
			"default: name it, as in `clean claude-scratchpad`, or use --include claude-scratchpad.",
		Find: claudeScratch,
	},
	{
		ID: "trash", Name: "Trash / Recycle Bin", Category: "trash",
		Description: "Items already in the OS trash still take up space until it is emptied.",
		Find: func(c *Context) ([]Finding, error) {
			size, items, err := trash.Usage()
			if err != nil || size <= 0 {
				return nil, nil
			}
			return []Finding{{Name: trash.Name(), Kind: plan.KindEmptyTrash, Size: size, Safety: Review,
				Note: strconv.FormatInt(items, 10) + " item(s); emptying is permanent"}}, nil
		},
	},
	{
		ID: "browser-cache", Name: "Browser caches", Category: "browser",
		Description: "Chrome, Edge, Brave, Chromium, Vivaldi, Opera and Firefox HTTP/code/GPU caches.",
		Find:        findBrowserCaches,
	},
	{
		ID: "npm-cache", Name: "npm cache", Category: "package-cache",
		Description: "npm's content-addressed download cache.",
		Find: func(c *Context) ([]Finding, error) {
			dir := byOS(filepath.Join(c.localAppData(), "npm-cache", "_cacache"),
				filepath.Join(c.Home, ".npm", "_cacache"), filepath.Join(c.Home, ".npm", "_cacache"))
			return dirFinding(dir, "npm cache", Safe, "re-downloaded on demand", 0), nil
		},
	},
	{
		ID: "yarn-cache", Name: "Yarn cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			var out []Finding
			out = append(out, dirFinding(byOS(filepath.Join(c.localAppData(), "Yarn", "Cache"),
				filepath.Join(c.macCaches(), "Yarn"), filepath.Join(c.xdgCache(), "yarn")),
				"Yarn cache", Safe, "re-downloaded on demand", 0)...)
			out = append(out, dirFinding(filepath.Join(c.Home, ".yarn", "berry", "cache"),
				"Yarn Berry cache", Safe, "re-downloaded on demand", 0)...)
			return out, nil
		},
	},
	{
		ID: "pnpm-store", Name: "pnpm store", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			dir := byOS(filepath.Join(c.localAppData(), "pnpm", "store"),
				filepath.Join(c.Home, "Library", "pnpm", "store"), filepath.Join(c.xdgData(), "pnpm", "store"))
			if !isDir(dir) {
				return nil, nil
			}
			f := Finding{Name: "pnpm store", Path: dir, Size: plan.DirSize(dir), Safety: Safe,
				Note: "prune removes only packages no project references; savings may be lower"}
			if c.has("pnpm") {
				f.Kind, f.Command = plan.KindCommand, []string{"pnpm", "store", "prune"}
			} else {
				f.Advice = "pnpm store prune"
			}
			return []Finding{f}, nil
		},
	},
	{
		ID: "pip-cache", Name: "pip cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			dir := byOS(filepath.Join(c.localAppData(), "pip", "Cache"),
				filepath.Join(c.macCaches(), "pip"), filepath.Join(c.xdgCache(), "pip"))
			return dirFinding(dir, "pip cache", Safe, "wheels re-downloaded on demand", 0), nil
		},
	},
	{
		ID: "uv-cache", Name: "uv cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			dir := byOS(filepath.Join(c.localAppData(), "uv", "cache"),
				filepath.Join(c.xdgCache(), "uv"), filepath.Join(c.xdgCache(), "uv"))
			return dirFinding(dir, "uv cache", Safe, "re-downloaded on demand", 0), nil
		},
	},
	{
		ID: "go-build-cache", Name: "Go build cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			if !c.has("go") {
				return nil, nil
			}
			dir, err := c.Output(c.Ctx, "go", "env", "GOCACHE")
			if err != nil || dir == "" || dir == "off" || !isDir(dir) {
				return nil, nil
			}
			return []Finding{{Name: "Go build cache", Path: dir, Kind: plan.KindCommand,
				Command: cmdGoCleanCache, Size: plan.DirSize(dir), Safety: Safe,
				Note: "rebuilt automatically; next builds are slower"}}, nil
		},
	},
	{
		ID: "go-mod-cache", Name: "Go module cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			if !c.has("go") {
				return nil, nil
			}
			dir, err := c.Output(c.Ctx, "go", "env", "GOMODCACHE")
			if err != nil || dir == "" || !isDir(dir) {
				return nil, nil
			}
			return []Finding{{Name: "Go module cache", Path: dir, Kind: plan.KindCommand,
				Command: cmdGoCleanModcache, Size: plan.DirSize(dir), Safety: Review,
				Note: "modules are re-downloaded; offline builds will fail until then"}}, nil
		},
	},
	{
		ID: "cargo-cache", Name: "Cargo registry cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			base := filepath.Join(c.Home, ".cargo")
			if v := c.Getenv("CARGO_HOME"); v != "" {
				base = v
			}
			var out []Finding
			out = append(out, dirFinding(filepath.Join(base, "registry", "cache"), "Cargo crate archives", Safe, "re-downloaded on demand", 0)...)
			out = append(out, dirFinding(filepath.Join(base, "registry", "src"), "Cargo extracted sources", Safe, "re-extracted on demand", 0)...)
			out = append(out, dirFinding(filepath.Join(base, "git", "checkouts"), "Cargo git checkouts", Safe, "re-fetched on demand", 0)...)
			return out, nil
		},
	},
	{
		ID: "gradle-cache", Name: "Gradle caches", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			base := filepath.Join(c.Home, ".gradle")
			if v := c.Getenv("GRADLE_USER_HOME"); v != "" {
				base = v
			}
			var out []Finding
			out = append(out, dirFinding(filepath.Join(base, "caches"), "Gradle caches", Review, "stop Gradle daemons first; re-downloaded on next build", 0)...)
			out = append(out, dirFinding(filepath.Join(base, "wrapper", "dists"), "Gradle wrapper distributions", Review, "re-downloaded on next build", 0)...)
			return out, nil
		},
	},
	{
		ID: "maven-repo", Name: "Maven local repository", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			return dirFinding(filepath.Join(c.Home, ".m2", "repository"), "Maven local repository", Review,
				"artifacts re-downloaded; locally installed SNAPSHOTs are lost", 0), nil
		},
	},
	{
		ID: "nuget-cache", Name: "NuGet packages cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			dir := filepath.Join(c.Home, ".nuget", "packages")
			if v := c.Getenv("NUGET_PACKAGES"); v != "" {
				dir = v
			}
			return dirFinding(dir, "NuGet global packages", Review, "restored on next build", 0), nil
		},
	},
	{
		ID: "composer-cache", Name: "Composer cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			dir := byOS(filepath.Join(c.localAppData(), "Composer"),
				filepath.Join(c.macCaches(), "composer"), filepath.Join(c.xdgCache(), "composer"))
			return dirFinding(dir, "Composer cache", Safe, "re-downloaded on demand", 0), nil
		},
	},
	{
		ID: "bun-cache", Name: "Bun install cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			return dirFinding(filepath.Join(c.Home, ".bun", "install", "cache"), "Bun install cache", Safe, "re-downloaded on demand", 0), nil
		},
	},
	{
		ID: "homebrew-cache", Name: "Homebrew downloads", Category: "package-cache", OS: []string{"darwin", "linux"},
		Find: func(c *Context) ([]Finding, error) {
			if !c.has("brew") {
				return nil, nil
			}
			dir, err := c.Output(c.Ctx, "brew", "--cache")
			if err != nil || !isDir(dir) {
				return nil, nil
			}
			return []Finding{{Name: "Homebrew download cache", Path: dir, Kind: plan.KindCommand,
				Command: cmdBrewCleanup, Size: plan.DirSize(dir), Safety: Safe,
				Note: "also removes outdated formula versions"}}, nil
		},
	},
	{
		ID: "conda-pkgs", Name: "Conda package cache", Category: "package-cache",
		Find: func(c *Context) ([]Finding, error) {
			var out []Finding
			for _, d := range []string{"miniconda3", "anaconda3", "miniforge3", "mambaforge"} {
				dir := filepath.Join(c.Home, d, "pkgs")
				if !isDir(dir) {
					continue
				}
				f := Finding{Name: "Conda package cache (" + d + ")", Path: dir, Size: plan.DirSize(dir), Safety: Review,
					Note: "tarballs and unused packages; environments keep working"}
				// `conda clean` cleans the conda on PATH; one command covers it,
				// other installs are advice.
				if c.has("conda") && !hasCommand(out) {
					f.Kind, f.Command = plan.KindCommand, cmdCondaClean
				} else {
					f.Advice = "conda clean --all"
				}
				out = append(out, f)
			}
			return out, nil
		},
	},
	{
		ID: "ml-caches", Name: "ML model caches", Category: "package-cache",
		Description: "Hugging Face hub, Playwright and Puppeteer browser downloads.",
		Find: func(c *Context) ([]Finding, error) {
			var out []Finding
			// Only the hub and datasets caches: HF_HOME also holds the login
			// token and accelerate config.
			hf := filepath.Join(c.xdgCache(), "huggingface")
			if v := c.Getenv("HF_HOME"); v != "" {
				hf = v
			}
			hub := filepath.Join(hf, "hub")
			if v := c.Getenv("HF_HUB_CACHE"); v != "" {
				hub = v
			}
			datasets := filepath.Join(hf, "datasets")
			if v := c.Getenv("HF_DATASETS_CACHE"); v != "" {
				datasets = v
			}
			out = append(out, dirFinding(hub, "Hugging Face models", Review, "downloaded models; re-downloaded when needed", 0)...)
			out = append(out, dirFinding(datasets, "Hugging Face datasets", Review, "downloaded datasets; re-downloaded when needed", 0)...)
			pw := byOS(filepath.Join(c.localAppData(), "ms-playwright"), filepath.Join(c.macCaches(), "ms-playwright"), filepath.Join(c.xdgCache(), "ms-playwright"))
			out = append(out, dirFinding(pw, "Playwright browsers", Review, "reinstall with `npx playwright install`", 0)...)
			out = append(out, dirFinding(filepath.Join(c.Home, ".cache", "puppeteer"), "Puppeteer browsers", Review, "re-downloaded on next install", 0)...)
			return out, nil
		},
	},
	{
		ID: "scratch-folders", Name: "Scratch folders", Category: "temp",
		Description: "Entries of the folders you declared with `dscowboy scratch add`, untouched for their idle days " +
			"(14 unless set); each goes whole or stays whole.",
		Find: findScratch,
	},
	{
		ID: "stray-caches", Name: "Caches in other places", Category: "package-cache",
		Description: "Hugging Face, Ollama, pip, uv, npm and PyTorch caches moved out of their usual places " +
			"(HF_HOME, cache_dir=, OLLAMA_MODELS ...), found in your saved scans: scan a drive to search it.",
		Find: findStrayCaches,
	},
	{
		ID: "docker", Name: "Docker leftovers", Category: "containers",
		Description: "Stopped containers, dangling images, unused networks and build cache.",
		Find:        findDocker,
	},
	{
		ID: "wsl-disks", Name: "WSL & Docker virtual disks", Category: "containers", OS: []string{"windows"},
		Description: "WSL and Docker Desktop disk files that grew and never shrank. Compacting needs Administrator; see `dscowboy vdisks`.",
		Find:        findVDisks,
	},
	{
		ID: "dev-artifacts", Name: "Dev build artifacts", Category: "dev", NeedsRoots: true,
		Description: "node_modules, Rust target/, Python caches, .NET bin/obj, virtualenvs and more under the given roots.",
		Find:        findDevArtifacts,
	},
	{
		ID: "old-downloads", Name: "Old installers & archives in Downloads", Category: "downloads",
		Description: "Installers, disk images and archives in Downloads older than 30 days.",
		Find:        findOldDownloads,
	},
	{
		ID: "xcode", Name: "Xcode caches", Category: "dev", OS: []string{"darwin"},
		Find: func(c *Context) ([]Finding, error) {
			dev := filepath.Join(c.Home, "Library", "Developer")
			var out []Finding
			out = append(out, dirFinding(filepath.Join(dev, "Xcode", "DerivedData"), "Xcode DerivedData", Safe, "rebuilt on next build", 0)...)
			out = append(out, dirFinding(filepath.Join(dev, "Xcode", "iOS DeviceSupport"), "iOS DeviceSupport", Review, "re-created when a device connects", 0)...)
			out = append(out, dirFinding(filepath.Join(dev, "Xcode", "Archives"), "Xcode Archives", Review, "old app archives; keep the ones you may need to symbolicate", 0)...)
			out = append(out, dirFinding(filepath.Join(dev, "CoreSimulator", "Caches"), "Simulator caches", Safe, "", 0)...)
			if c.has("xcrun") && isDir(filepath.Join(dev, "CoreSimulator", "Devices")) {
				out = append(out, Finding{Name: "Unavailable simulators", Kind: plan.KindCommand,
					Command: cmdSimctlDelete, Size: 1, Safety: Safe,
					Note: "size unknown until run"})
			}
			return out, nil
		},
	},
	{
		ID: "os-caches", Name: "OS caches & logs", Category: "system",
		Description: "Crash dumps, shader caches, thumbnails, logs; system-wide items are advised, not touched.",
		Find:        findOSCaches,
	},
}

var chromiumBrowsers = []struct {
	name               string
	win, darwin, linux string
}{
	{"Chrome", `Google\Chrome\User Data`, "Google/Chrome", "google-chrome"},
	{"Edge", `Microsoft\Edge\User Data`, "Microsoft Edge", "microsoft-edge"},
	{"Brave", `BraveSoftware\Brave-Browser\User Data`, "BraveSoftware/Brave-Browser", "BraveSoftware/Brave-Browser"},
	{"Chromium", `Chromium\User Data`, "Chromium", "chromium"},
	{"Vivaldi", `Vivaldi\User Data`, "Vivaldi", "vivaldi"},
	{"Opera", `Opera Software\Opera Stable`, "com.operasoftware.Opera", "opera"},
}

var chromiumCacheDirs = []string{"Cache", "Code Cache", "GPUCache", filepath.Join("Service Worker", "CacheStorage")}

func findBrowserCaches(c *Context) ([]Finding, error) {
	var out []Finding
	const note = "close the browser first; logins and history are not affected"
	for _, b := range chromiumBrowsers {
		var base string
		switch runtime.GOOS {
		case "windows":
			base = filepath.Join(c.localAppData(), b.win)
		case "darwin":
			// Chromium keeps its disk cache under ~/Library/Caches on macOS.
			base = filepath.Join(c.macCaches(), b.darwin)
		default:
			base = filepath.Join(c.xdgCache(), b.linux)
		}
		profiles := []string{base}
		if entries, err := os.ReadDir(base); err == nil {
			for _, e := range entries {
				if e.IsDir() && (e.Name() == "Default" || strings.HasPrefix(e.Name(), "Profile ")) {
					profiles = append(profiles, filepath.Join(base, e.Name()))
				}
			}
		}
		for _, p := range profiles {
			for _, d := range chromiumCacheDirs {
				label := b.name + " " + strings.ToLower(filepath.Base(d))
				if p != base {
					label += " (" + filepath.Base(p) + ")"
				}
				out = append(out, dirFinding(filepath.Join(p, d), label, Safe, note, 0)...)
			}
		}
	}
	// Firefox: cache2 lives in the local (not roaming) profile directory.
	var ffBase string
	switch runtime.GOOS {
	case "windows":
		ffBase = filepath.Join(c.localAppData(), "Mozilla", "Firefox", "Profiles")
	case "darwin":
		ffBase = filepath.Join(c.macCaches(), "Firefox", "Profiles")
	default:
		ffBase = filepath.Join(c.xdgCache(), "mozilla", "firefox")
	}
	if entries, err := os.ReadDir(ffBase); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				out = append(out, dirFinding(filepath.Join(ffBase, e.Name(), "cache2"), "Firefox cache ("+e.Name()+")", Safe, note, 0)...)
			}
		}
	}
	return out, nil
}

var dockerSize = regexp.MustCompile(`^([\d.]+)\s*([kKMGTP]?B)`)

func parseDockerSize(s string) int64 {
	m := dockerSize.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	mult := map[string]float64{"B": 1, "kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12, "PB": 1e15}[m[2]]
	return int64(math.Round(v * mult)) // 20.77 * 1e9 is 20769999999.999996
}

// dockerProbeTimeout bounds the "is the engine up?" check.
const dockerProbeTimeout = 4 * time.Second

func findDocker(c *Context) ([]Finding, error) {
	if !c.has("docker") {
		return nil, nil
	}
	// The Docker CLI blocks for a long time when Docker Desktop is installed
	// but its engine isn't answering, so ask it briefly first.
	probe, cancel := context.WithTimeout(c.Ctx, dockerProbeTimeout)
	_, perr := c.Output(probe, "docker", "version", "--format", "{{.Server.Version}}")
	cancel()
	if perr != nil {
		// Say so rather than report nothing: an engine that is merely stopped
		// can still be sitting on tens of gigabytes.
		return []Finding{{Name: "Docker (engine not running, so not measured)", Safety: Review,
			Advice: "start Docker, then run dscowboy junk docker"}}, nil
	}
	out, err := c.Output(c.Ctx, "docker", "system", "df", "--format", "{{json .}}")
	if err != nil || out == "" {
		return nil, nil // daemon stopped between the two calls: nothing to report
	}
	var total, volumes int64
	var parts []string
	for _, line := range strings.Split(out, "\n") {
		var row struct {
			Type        string `json:"Type"`
			Reclaimable string `json:"Reclaimable"`
		}
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		n := parseDockerSize(row.Reclaimable)
		if strings.EqualFold(row.Type, "Local Volumes") {
			volumes = n // system prune does not remove volumes
			continue
		}
		if n > 0 {
			total += n
			parts = append(parts, row.Type)
		}
	}
	var fs []Finding
	if total > 0 {
		fs = append(fs, Finding{Name: "Docker reclaimable data", Kind: plan.KindCommand,
			Command: cmdDockerPrune, Size: total, Safety: Review,
			Note: "removes stopped containers, unused images (pulled again when needed), unused networks and build cache (" +
				strings.Join(parts, ", ") + "); volumes are kept"})
	}
	if volumes > 0 {
		// Unused volumes are often databases, so dscowboy never removes them.
		fs = append(fs, Finding{Name: "Docker volumes no container uses (may hold databases)", Size: volumes, Safety: Review,
			Advice: "docker volume ls --filter dangling=true; remove one with docker volume rm <name>, or all of them with docker volume prune --all"})
	}
	return fs, nil
}

var downloadExts = map[string]bool{
	".exe": true, ".msi": true, ".msix": true, ".dmg": true, ".pkg": true, ".iso": true, ".img": true,
	".zip": true, ".7z": true, ".rar": true, ".tar": true, ".gz": true, ".tgz": true, ".xz": true,
	".deb": true, ".rpm": true, ".appimage": true,
}

var archiveExts = map[string]bool{".zip": true, ".7z": true, ".rar": true, ".tar": true, ".gz": true, ".tgz": true, ".xz": true}

func hasCommand(fs []Finding) bool {
	for _, f := range fs {
		if f.Kind == plan.KindCommand {
			return true
		}
	}
	return false
}

func findOldDownloads(c *Context) ([]Finding, error) {
	dir := filepath.Join(c.Home, "Downloads")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	cut := time.Now().Add(-30 * day)
	var out []Finding
	for _, e := range entries {
		if e.IsDir() || !downloadExts[strings.ToLower(filepath.Ext(e.Name()))] {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.ModTime().After(cut) || info.Size() < 1<<20 {
			continue
		}
		age := int(time.Since(info.ModTime()).Hours() / 24)
		note := strconv.Itoa(age) + " days old; installers and disk images are usually re-downloadable"
		if archiveExts[strings.ToLower(filepath.Ext(e.Name()))] {
			note = strconv.Itoa(age) + " days old; archives can hold your own files, so check before removing"
		}
		out = append(out, Finding{Name: "Old download: " + e.Name(), Path: filepath.Join(dir, e.Name()),
			Kind: plan.KindTrash, Size: info.Size(), Safety: Review, Note: note})
	}
	return out, nil
}

// vdiskMinSize hides small virtual disks (Docker's own system disk, fresh distros).
const vdiskMinSize = 1 << 30

func findVDisks(c *Context) ([]Finding, error) {
	if c.VDisks == nil {
		return nil, nil
	}
	disks, err := c.VDisks(c.Ctx)
	var out []Finding
	for _, d := range disks {
		if d.Size < vdiskMinSize {
			continue
		}
		name := "WSL disk: " + d.Name
		if d.Kind == "docker" {
			name = d.Name + " disk"
		}
		note := "how much is reclaimable is unknown until compacted"
		if r := d.Reclaimable(); r > 0 {
			name += fmt.Sprintf(" (~%s reclaimable)", ui.Bytes(r))
			note = ""
		}
		out = append(out, Finding{Name: name, Path: d.Path, Size: d.Size, Safety: Review, Note: note,
			Advice: "dscowboy vdisks compact (in an Administrator terminal)"})
	}
	return out, err
}

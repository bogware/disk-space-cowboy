package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/dupes"
	"github.com/bogware/disk-space-cowboy/internal/health"
	"github.com/bogware/disk-space-cowboy/internal/junk"
	"github.com/bogware/disk-space-cowboy/internal/llm"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
	"github.com/bogware/disk-space-cowboy/internal/volumes"
)

// tool is an agent capability.
type tool struct {
	spec llm.ToolSpec
	run  func(ctx context.Context, a *Agent, args json.RawMessage) (any, error)
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func integer(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func strList(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

const pathDesc = "Absolute path, ~/relative path, or a path handle such as @p3 exactly as shown in earlier results."

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{}`)
	}
	err := strictDecode(raw, &v)
	if err == nil {
		return v, nil
	}
	// Smaller models often quote numbers and booleans ("count": "20") or
	// send null for optional fields. Coerce those by the field's real type.
	if fixed, ok := coerceArgs(raw, reflect.TypeOf(v)); ok {
		var w T
		if strictDecode(fixed, &w) == nil {
			return w, nil
		}
	}
	return v, fmt.Errorf("invalid arguments: %v", err)
}

func strictDecode(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// coerceArgs rewrites string-typed numbers and booleans, and nulls, to match
// the struct t's fields. It reports false when nothing could be changed.
func coerceArgs(raw json.RawMessage, t reflect.Type) (json.RawMessage, bool) {
	if t.Kind() != reflect.Struct {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	kinds := map[string]reflect.Kind{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "" {
			name = f.Name
		}
		kinds[name] = f.Type.Kind()
	}
	changed := false
	for k, val := range m {
		if val == nil {
			delete(m, k)
			changed = true
			continue
		}
		str, isStr := val.(string)
		if !isStr {
			continue
		}
		str = strings.TrimSpace(str)
		switch kinds[k] {
		case reflect.Int, reflect.Int64, reflect.Int32:
			if n, err := strconv.ParseFloat(str, 64); err == nil && n == float64(int64(n)) {
				m[k] = int64(n)
				changed = true
			}
		case reflect.Float64, reflect.Float32:
			if n, err := strconv.ParseFloat(str, 64); err == nil {
				m[k] = n
				changed = true
			}
		case reflect.Bool:
			if b, err := strconv.ParseBool(str); err == nil {
				m[k] = b
				changed = true
			}
		}
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(m)
	return out, err == nil
}

func (a *Agent) resolvePath(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("path is required")
	}
	real := a.Redactor.Resolve(p)
	if strings.HasPrefix(real, "@p") {
		return "", fmt.Errorf("unknown path handle %s", p)
	}
	abs, err := filepath.Abs(real)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(abs); err != nil {
		return "", fmt.Errorf("%s: not found", p)
	}
	return abs, nil
}

func (a *Agent) tools() []tool {
	return []tool{
		{
			spec: llm.ToolSpec{Name: "list_volumes", Description: "List mounted volumes with size, used, free and a fill-up forecast.", Schema: obj(map[string]any{})},
			run: func(ctx context.Context, _ *Agent, _ json.RawMessage) (any, error) {
				vols, err := volumes.List(ctx)
				if err != nil {
					return nil, err
				}
				h := volumes.NewHistory(a.Deps.StateDir)
				samples, _ := h.Load()
				volumes.Annotate(vols, samples, time.Now())
				type v struct {
					Mount, FS, Size, Used, Free, UsedPct, Outlook string
				}
				var out []v
				for _, x := range vols {
					o := "not enough history"
					if f := x.Forecast; f != nil {
						o = fmt.Sprintf("%s/day", ui.Bytes(int64(f.BytesPerDay)))
						if f.DaysLeft != nil {
							o += ", " + ui.FullIn(*f.DaysLeft)
							if f.OldRate {
								o += " at the rate it filled before its latest cleanup"
							}
						}
					}
					out = append(out, v{x.Mountpoint, x.FSType, ui.Bytes(x.Total), ui.Bytes(x.Used), ui.Bytes(x.Free), ui.Percent(x.Used, x.Total), o})
				}
				return out, nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "scan_directory", Description: "Scan a directory (read-only) and return its biggest subfolders as a size tree plus totals. Results are cached for a few minutes.",
				Schema: obj(map[string]any{"path": str(pathDesc), "depth": integer("Tree depth, 1-4 (default 2)"),
					"top": integer("Children per folder, 1-30 (default 10)"), "fresh": boolean("Ignore cached results")}, "path")},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
				args, err := decode[struct {
					Path  string `json:"path"`
					Depth int    `json:"depth"`
					Top   int    `json:"top"`
					Fresh bool   `json:"fresh"`
				}](raw)
				if err != nil {
					return nil, err
				}
				res, err := a.scan(ctx, args.Path, args.Fresh)
				if err != nil {
					return nil, err
				}
				depth := clamp(args.Depth, 1, 4, 2)
				top := clamp(args.Top, 1, 30, 10)
				return map[string]any{"root": res.Root, "total": ui.Bytes(res.TotalSize), "files": res.Files, "folders": res.Dirs,
					"unreadable_items": res.Errors, "tree": treeView(res.Tree, depth, top)}, nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "what_grew", Description: "Show which folders under a directory grew or shrank since an earlier scan (every scan is recorded; kept 90 days). Use it when the user asks why space is disappearing or what changed.",
				Schema: obj(map[string]any{"path": str(pathDesc), "since": str("Compare with the newest scan at least this old, e.g. 24h, 7d, 2w (default: the previous scan)"),
					"fresh": boolean("Rescan now instead of using a scan from the last few minutes")}, "path")},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
				args, err := decode[struct {
					Path  string `json:"path"`
					Since string `json:"since"`
					Fresh bool   `json:"fresh"`
				}](raw)
				if err != nil {
					return nil, err
				}
				age, err := ui.ParseAge(args.Since)
				if err != nil {
					return nil, err
				}
				res, err := a.scan(ctx, args.Path, args.Fresh)
				if err != nil {
					return nil, err
				}
				cutoff := res.ScannedAt
				if age > 0 {
					cutoff = time.Now().Add(-age)
				}
				var snaps *scan.Snapshots
				if a.Deps.ScanCache != nil {
					snaps = a.Deps.ScanCache.Snapshots
				}
				base, err := snaps.Baseline(a.scanOptions(res.Root), res.Root, res.ScannedAt, cutoff)
				if err != nil {
					return nil, err
				}
				if base == nil {
					return map[string]any{"root": res.Root, "result": "no earlier scan of this folder to compare with; this scan is now recorded for next time"}, nil
				}
				return growthView(scan.Compare(base, scan.FromResult(res), 0, 15)), nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "largest_files", Description: "List the largest files under a directory.",
				Schema: obj(map[string]any{"path": str(pathDesc), "count": integer("How many (default 20, max 100)")}, "path")},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
				args, err := decode[struct {
					Path  string `json:"path"`
					Count int    `json:"count"`
				}](raw)
				if err != nil {
					return nil, err
				}
				res, err := a.scan(ctx, args.Path, false)
				if err != nil {
					return nil, err
				}
				return fileView(res.LargestFiles, clamp(args.Count, 1, 100, 20)), nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "file_types", Description: "Break down usage under a directory by file category and extension.",
				Schema: obj(map[string]any{"path": str(pathDesc)}, "path")},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
				args, err := decode[struct {
					Path string `json:"path"`
				}](raw)
				if err != nil {
					return nil, err
				}
				res, err := a.scan(ctx, args.Path, false)
				if err != nil {
					return nil, err
				}
				cats := map[string]int64{}
				for _, t := range res.Types {
					cats[t.Category] += t.Size
				}
				var top []map[string]any
				for i, t := range res.Types {
					if i >= 15 {
						break
					}
					top = append(top, map[string]any{"ext": t.Ext, "category": t.Category, "size": ui.Bytes(t.Size), "files": t.Count})
				}
				catOut := map[string]string{}
				for k, v := range cats {
					catOut[k] = ui.Bytes(v)
				}
				return map[string]any{"categories": catOut, "top_extensions": top}, nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "stale_files", Description: "Find large files not modified for a long time under a directory.",
				Schema: obj(map[string]any{"path": str(pathDesc), "days": integer("Untouched for at least N days (default 180)")}, "path")},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
				args, err := decode[struct {
					Path string `json:"path"`
					Days int    `json:"days"`
				}](raw)
				if err != nil {
					return nil, err
				}
				p, err := a.resolvePath(args.Path)
				if err != nil {
					return nil, err
				}
				days := clamp(args.Days, 1, 3650, 180)
				res, _, err := scan.RunCached(ctx, a.Deps.ScanCache, scan.Options{Root: p, OneFileSystem: true,
					StaleAfter: time.Duration(days) * 24 * time.Hour, StaleMinSize: 50 << 20}, false)
				if err != nil {
					return nil, err
				}
				return fileView(res.Stale, 40), nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "find_junk", Description: "Run read-only junk detectors (temp files, trash, browser and package caches, Docker, old installers in Downloads, OS caches; dev build artifacts like node_modules when roots are given). Returns findings with ids usable in propose_plan.",
				Schema: obj(map[string]any{
					"detectors": strList("Optional detector ids or categories to limit the search (temp, trash, browser, package-cache, containers, dev, downloads, system)."),
					"roots":     strList("Project folders to search for build artifacts (enables the dev-artifacts detector)."),
				})},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
				args, err := decode[struct {
					Detectors []string `json:"detectors"`
					Roots     []string `json:"roots"`
				}](raw)
				if err != nil {
					return nil, err
				}
				var roots []string
				for _, r := range args.Roots {
					p, err := a.resolvePath(r)
					if err != nil {
						return nil, err
					}
					roots = append(roots, p)
				}
				rep, err := junk.Run(ctx, junk.Options{Only: args.Detectors, Roots: roots, Guard: a.Deps.Guard, Idle: a.Deps.Idle, Records: a.Deps.ScanCache.Records, Scratch: a.Deps.Scratch}, nil)
				if err != nil {
					return nil, err
				}
				a.lastJunk = rep
				var fs []map[string]any
				for _, f := range rep.Findings {
					m := map[string]any{"id": f.ID, "name": f.Name, "size": ui.Bytes(f.Size), "safety": f.Safety, "action": string(f.Kind)}
					if f.Path != "" {
						m["path"] = f.Path
					}
					if f.Note != "" {
						m["note"] = f.Note
					}
					if f.Advice != "" {
						m["user_must_run"] = f.Advice
						m["action"] = "advice-only"
					}
					fs = append(fs, m)
				}
				out := map[string]any{"total_reclaimable": ui.Bytes(rep.Total), "findings": fs, "errors": rep.Errors}
				if len(rep.Protected) > 0 {
					var kept []map[string]any
					for _, f := range rep.Protected {
						kept = append(kept, map[string]any{"name": f.Name, "size": ui.Bytes(f.Size), "note": f.Note})
					}
					out["protected_not_offered"] = kept
				}
				return out, nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "find_duplicates", Description: "Find duplicate files (verified by SHA-256) under the given folders. Returns groups with ids usable in propose_plan.",
				Schema: obj(map[string]any{"paths": strList("Folders to search. " + pathDesc), "min_size": str("Ignore files smaller than this, e.g. 1MB (default)")}, "paths")},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
				args, err := decode[struct {
					Paths   []string `json:"paths"`
					MinSize string   `json:"min_size"`
				}](raw)
				if err != nil {
					return nil, err
				}
				if len(args.Paths) == 0 {
					return nil, errors.New("paths is required")
				}
				var roots []string
				for _, r := range args.Paths {
					p, err := a.resolvePath(r)
					if err != nil {
						return nil, err
					}
					roots = append(roots, p)
				}
				min := int64(1 << 20)
				if args.MinSize != "" {
					if min, err = ui.ParseBytes(args.MinSize); err != nil {
						return nil, err
					}
				}
				res, err := dupes.Find(ctx, dupes.Options{Roots: roots, MinSize: min, Exclude: a.Deps.Exclude})
				if err != nil {
					return nil, err
				}
				a.lastDupes = res
				var groups []map[string]any
				for i, g := range res.Groups {
					if i >= 30 {
						break
					}
					var files []map[string]any
					for _, f := range g.Files {
						files = append(files, map[string]any{"path": f.Path, "modified": f.ModTime.Format("2006-01-02")})
					}
					groups = append(groups, map[string]any{"group": i + 1, "size_each": ui.Bytes(g.Size), "wasted": ui.Bytes(g.Wasted), "files": files})
				}
				return map[string]any{"total_wasted": ui.Bytes(res.Wasted), "groups_total": len(res.Groups), "files_scanned": res.Scanned, "groups": groups}, nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "disk_health", Description: "Check physical disk health and rate each disk 0-100 (A-F) with the reasons it lost points: SMART status, reallocated and pending sectors, read errors, wear, temperature, age, and how full and how fast filling its volumes are. Space alone costs at most 45 points.", Schema: obj(map[string]any{})},
			run: func(ctx context.Context, _ *Agent, _ json.RawMessage) (any, error) {
				if a.Deps.Checkup != nil {
					return a.Deps.Checkup(ctx)
				}
				rep, err := health.Check(ctx)
				if rep == nil {
					return nil, err
				}
				for i := range rep.Disks {
					rep.Disks[i].Serial = "" // never sent to a model
				}
				return rep, nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "doctor", Description: "Examine every disk (health scores, volumes, forecasts, junk) and return prescriptions, most urgent first: severity, title, why, the command to run (admin when it needs an Administrator terminal), and in_plan for safe cleanups on volumes that need space. Use it when asked what to fix, what's wrong, or where to start; build any cleanup with find_junk and propose_plan.", Schema: obj(map[string]any{})},
			run: func(ctx context.Context, _ *Agent, _ json.RawMessage) (any, error) {
				if a.Deps.Doctor == nil {
					return nil, errors.New("doctor is not available here")
				}
				return a.Deps.Doctor(ctx)
			},
		},
		{
			spec: llm.ToolSpec{Name: "list_plans", Description: "List recent cleanup plans and their status.", Schema: obj(map[string]any{})},
			run: func(context.Context, *Agent, json.RawMessage) (any, error) {
				plans, err := a.Deps.Plans.List()
				if err != nil {
					return nil, err
				}
				var out []map[string]any
				for i, p := range plans {
					if i >= 10 {
						break
					}
					out = append(out, map[string]any{"id": p.ID, "title": p.Title, "status": p.Status, "actions": len(p.Actions), "size": ui.Bytes(p.TotalSize())})
				}
				return out, nil
			},
		},
		{
			spec: llm.ToolSpec{Name: "propose_plan", Description: `Propose a cleanup plan to the human. You cannot change anything yourself: this shows the plan, the human approves all, some or none, and approved actions run. The result tells you what they decided and what happened.
Items (each one of):
- {"finding_id": "npm-cache#1"} from find_junk
- {"duplicate_group": 3, "keep": "oldest|newest|shortest"} from find_duplicates (trashes every other copy)
- {"path": "..."} for a specific file or folder; it goes to the OS trash so the person can undo it. (To clear caches, use their finding_id instead.)`,
				Schema: obj(map[string]any{
					"title": str("Short plan title"),
					"items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
						"finding_id": str("Junk finding id"), "duplicate_group": integer("Duplicate group number"),
						"keep": str("Which duplicate copy to keep"), "path": str(pathDesc), "action": str("ignored: path items always go to the trash"),
						"reason": str("Why this item is safe to remove"),
					}, "additionalProperties": false}},
				}, "title", "items")},
			run: func(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) { return a.proposePlan(ctx, raw) },
		},
	}
}

type planItem struct {
	FindingID      string `json:"finding_id"`
	DuplicateGroup int    `json:"duplicate_group"`
	Keep           string `json:"keep"`
	Path           string `json:"path"`
	Action         string `json:"action"`
	Reason         string `json:"reason"`
}

func (a *Agent) proposePlan(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[struct {
		Title string     `json:"title"`
		Items []planItem `json:"items"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if len(args.Items) == 0 {
		return nil, errors.New("items is required")
	}
	p := plan.New(a.Redactor.Reveal(args.Title), "agent:"+a.Provider.Name())
	var problems []string
	for _, it := range args.Items {
		switch {
		case it.FindingID != "":
			if a.lastJunk == nil {
				problems = append(problems, it.FindingID+": run find_junk first")
				continue
			}
			f := a.lastJunk.Find(it.FindingID)
			if f == nil {
				problems = append(problems, it.FindingID+": unknown finding id")
				continue
			}
			for _, e := range junk.AddToPlan(p, a.Deps.Guard, []junk.Finding{*f}, false) {
				problems = append(problems, e.Error())
			}
		case it.DuplicateGroup > 0:
			if a.lastDupes == nil || it.DuplicateGroup > len(a.lastDupes.Groups) {
				problems = append(problems, fmt.Sprintf("duplicate group %d: unknown (run find_duplicates first)", it.DuplicateGroup))
				continue
			}
			keep := dupes.KeepOldest
			if it.Keep != "" {
				if k, err := dupes.ParseKeep(it.Keep); err == nil {
					keep = k
				}
			}
			for _, e := range dupes.AddToPlan(p, a.Deps.Guard, []dupes.Group{a.lastDupes.Groups[it.DuplicateGroup-1]}, keep) {
				problems = append(problems, e.Error())
			}
		case it.Path != "":
			path, err := a.resolvePath(it.Path)
			if err != nil {
				problems = append(problems, err.Error())
				continue
			}
			// Paths named by the model always go to the trash, so a mistaken or
			// injected proposal can be undone. Permanent removal is left to
			// detector findings and to the person (`dscowboy trash --permanent`).
			kind := plan.KindTrash
			if it.Action == "delete" {
				problems = append(problems, a.Redactor.Path(path)+": will be moved to the trash, not deleted permanently")
			}
			reason := it.Reason
			if reason == "" {
				reason = "suggested by " + ui.DocName
			}
			if _, err := p.AddPath(a.Deps.Guard, kind, path, a.Redactor.Reveal(reason), "agent", -1); err != nil {
				problems = append(problems, a.Redactor.Path(path)+": "+err.Error())
			}
		default:
			problems = append(problems, "item needs finding_id, duplicate_group or path")
		}
	}
	result := map[string]any{"plan_id": p.ID}
	if len(problems) > 0 {
		result["rejected_items"] = problems
	}
	if len(p.Actions) == 0 && len(p.Notes) == 0 {
		result["status"] = "nothing to do: no valid items"
		return result, nil
	}
	if err := a.Deps.Plans.Save(p); err != nil {
		return nil, err
	}
	if a.Approve == nil {
		result["status"] = "saved; this mode cannot ask for approval. The user can run `dscowboy plan apply " + p.ID + "`."
		return result, nil
	}
	ids, err := a.Approve(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("approval: %w", err)
	}
	if len(ids) == 0 {
		p.Status = plan.StatusDeclined
		_ = a.Deps.Plans.Save(p)
		result["status"] = "declined by the user; nothing was changed"
		return result, nil
	}
	rep := a.Deps.Executor.Apply(ctx, p, ids, nil)
	_ = a.Deps.Plans.Save(p)
	if a.OnPlanApplied != nil {
		a.OnPlanApplied(p, rep)
	}
	var outcomes []map[string]any
	for _, r := range rep.Results {
		act := p.Action(r.ActionID)
		o := map[string]any{"item": act.Describe(), "ok": r.OK}
		if r.Error != "" {
			o["note"] = r.Error
		}
		outcomes = append(outcomes, o)
	}
	result["status"] = fmt.Sprintf("user approved %d of %d action(s)", len(ids), len(p.Actions))
	result["freed"] = ui.Bytes(rep.Freed)
	result["results"] = outcomes
	if hasTrash(p, ids) {
		result["undo"] = "trashed items can be restored with `dscowboy undo`"
	}
	return result, nil
}

func hasTrash(p *plan.Plan, ids []int) bool {
	for _, id := range ids {
		if a := p.Action(id); a != nil && a.Kind == plan.KindTrash {
			return true
		}
	}
	return false
}

func (a *Agent) scan(ctx context.Context, path string, fresh bool) (*scan.Result, error) {
	p, err := a.resolvePath(path)
	if err != nil {
		return nil, err
	}
	opts := a.scanOptions(p)
	res, _, err := scan.RunCached(ctx, a.Deps.ScanCache, opts, fresh)
	return res, err
}

func (a *Agent) scanOptions(root string) scan.Options {
	return scan.Options{Root: root, OneFileSystem: true, Exclude: a.Deps.Exclude}
}

type changeView struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Note   string `json:"note,omitempty"`
}

func growthView(d *scan.Diff) map[string]any {
	conv := func(list []scan.Change) []changeView {
		out := make([]changeView, 0, len(list))
		for _, c := range list {
			v := changeView{Path: c.Path, Change: fmt.Sprintf("%+d bytes (%s)", c.Delta, ui.Bytes(abs64(c.Delta)))}
			switch {
			case c.New:
				v.Note = "new folder"
			case c.Gone:
				v.Note = "folder no longer exists"
			case c.Rest:
				v.Note = "files and small folders directly inside"
			case c.WasSmall:
				v.Note, v.After = "was under 1 MB before", ui.Bytes(c.After)
			case c.NowSmall:
				v.Note, v.Before = "is under 1 MB now", ui.Bytes(c.Before)
			default:
				v.Before, v.After = ui.Bytes(c.Before), ui.Bytes(c.After)
			}
			out = append(out, v)
		}
		return out
	}
	return map[string]any{"root": d.Root, "since": d.Since.Format(time.RFC3339), "before": ui.Bytes(d.Before), "after": ui.Bytes(d.After),
		"net": fmt.Sprintf("%+d bytes", d.Delta), "grew_total": ui.Bytes(d.Grown), "shrank_total": ui.Bytes(d.Shrunk),
		"smallest_change_listed": ui.Bytes(d.Min), "grew": conv(d.Grew), "shrank": conv(d.Shrank), "some_items_unreadable": d.Unreadable}
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

func clamp(v, lo, hi, def int) int {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

type treeNode struct {
	Path     string      `json:"path"`
	Size     string      `json:"size"`
	Files    int64       `json:"files"`
	Children []*treeNode `json:"children,omitempty"`
	More     string      `json:"more,omitempty"`
}

func treeView(root *scan.DirNode, depth, top int) *treeNode {
	var walk func(n *scan.DirNode, path string, d int) *treeNode
	walk = func(n *scan.DirNode, path string, d int) *treeNode {
		t := &treeNode{Path: path, Size: ui.Bytes(n.Size), Files: n.Files}
		if d >= depth {
			return t
		}
		for i, c := range n.Children {
			if i >= top {
				var rest int64
				for _, x := range n.Children[top:] {
					rest += x.Size
				}
				t.More = fmt.Sprintf("%d more folders, %s", len(n.Children)-top, ui.Bytes(rest))
				break
			}
			t.Children = append(t.Children, walk(c, filepath.Join(path, c.Name), d+1))
		}
		return t
	}
	return walk(root, root.Name, 0)
}

func fileView(files []scan.FileEntry, n int) []map[string]any {
	sorted := append([]scan.FileEntry(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Size > sorted[j].Size })
	var out []map[string]any
	for i, f := range sorted {
		if i >= n {
			break
		}
		out = append(out, map[string]any{"path": f.Path, "size": ui.Bytes(f.Size), "modified": f.ModTime.Format("2006-01-02")})
	}
	return out
}

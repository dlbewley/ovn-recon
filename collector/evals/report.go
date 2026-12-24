package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// A run directory holds:
//
//	results.jsonl   one line per attempt that produced an answer, graded
//	errors.jsonl    one line per attempt that produced none (API error,
//	                refusal, cut at max_tokens): never counted as pass or fail
//	transcripts/    <task>.<rep>.json: every turn, tool call and tool result
//	summary.md      the per-task table
const (
	resultsFile = "results.jsonl"
	errorsFile  = "errors.jsonl"
	summaryFile = "summary.md"
)

func scored(r run) bool { return r.Status == statusOK || r.Status == statusMaxTurns }

func writeRuns(dir string, runs []run) error {
	if err := os.MkdirAll(filepath.Join(dir, "transcripts"), 0o755); err != nil {
		return err
	}
	results, failures := []run{}, []run{}
	for _, r := range runs {
		if err := writeJSON(filepath.Join(dir, "transcripts", fmt.Sprintf("%s.%d.json", r.Task, r.Rep)), r); err != nil {
			return err
		}
		// The lines keep the order of calls and their sizes, not the results.
		r.Transcript = nil
		r.ToolCalls = slices.Clone(r.ToolCalls)
		for i := range r.ToolCalls {
			r.ToolCalls[i].Result = ""
		}
		if scored(r) {
			results = append(results, r)
		} else {
			failures = append(failures, r)
		}
	}
	if err := writeLines(filepath.Join(dir, resultsFile), results); err != nil {
		return err
	}
	if err := writeLines(filepath.Join(dir, errorsFile), failures); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, summaryFile), []byte(summarise(results, failures)), 0o644)
}

func writeLines(path string, runs []run) error {
	var out strings.Builder
	for _, r := range runs {
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(out.String()), 0o644)
}

func readLines(path string) ([]run, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	out := []run{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1024*1024), 64*1024*1024)
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		var r run
		if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, r)
	}
	return out, scanner.Err()
}

// taskStats is one task's attempts added up.
type taskStats struct {
	Task       string
	Answerable bool
	Runs       int
	Passes     int
	ToolCalls  int
	ToolErrors int
	Cut        int
	MaxTurns   int
	Tokens     int64
	Output     int64
	Tools      map[string]int
	Failures   []string
	// Millis is how long each call of a tool took, by bare tool name.
	Millis map[string][]int64
}

func (s taskStats) meanCalls() float64 { return float64(s.ToolCalls) / float64(max(s.Runs, 1)) }
func (s taskStats) meanTokens() int64  { return s.Tokens / int64(max(s.Runs, 1)) }

func statsByTask(results []run) (map[string]*taskStats, []string) {
	byTask := map[string]*taskStats{}
	for _, r := range results {
		s := byTask[r.Task]
		if s == nil {
			s = &taskStats{Task: r.Task, Answerable: r.Answerable, Tools: map[string]int{}, Millis: map[string][]int64{}}
			byTask[r.Task] = s
		}
		s.Runs++
		if r.Grade.Pass {
			s.Passes++
		} else {
			s.Failures = append(s.Failures, fmt.Sprintf("rep %d: %s", r.Rep, r.Grade))
		}
		s.ToolCalls += len(r.ToolCalls)
		s.ToolErrors += r.ToolErrors
		s.Cut += r.CutResults
		if r.Status == statusMaxTurns {
			s.MaxTurns++
		}
		s.Tokens += r.Usage.Total()
		s.Output += r.Usage.Output
		for _, call := range r.ToolCalls {
			// Without the gateway's prefix, so a run through a gateway reads
			// like one without.
			name := bareToolName(call.Name, r.ToolPrefix)
			s.Tools[name]++
			s.Millis[name] = append(s.Millis[name], call.Millis)
		}
	}
	// Report in the order the tasks are defined, then anything unknown.
	order := []string{}
	for _, t := range tasks {
		if byTask[t.ID] != nil {
			order = append(order, t.ID)
		}
	}
	extra := []string{}
	for id := range byTask {
		if !slices.Contains(order, id) {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	return byTask, append(order, extra...)
}

func toolMix(tools map[string]int) string {
	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := []string{}
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s×%d", name, tools[name]))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " ")
}

func summarise(results, failures []run) string {
	byTask, order := statsByTask(results)
	var out strings.Builder
	label, model, effort := "", "", ""
	if len(results) > 0 {
		label, model, effort = results[0].Label, results[0].ServedModel, results[0].Effort
	}
	fmt.Fprintf(&out, "# Eval run: %s\n\n", label)
	fmt.Fprintf(&out, "Model %s, effort %s. %d graded attempts over %d tasks; %d attempts produced no answer (errors.jsonl) and are not counted.\n\n", model, effort, len(results), len(order), len(failures))
	if len(results) > 0 && results[0].Remote {
		fmt.Fprintf(&out, "Run against a server that was already up, not the fixture collector. Tool names are shown without the prefix %q.\n\n", results[0].ToolPrefix)
	}
	out.WriteString("| Task | Pass | Tool calls (mean) | Tool errors | Tokens (mean) | Tools called, all attempts |\n|---|---|---|---|---|---|\n")
	total := taskStats{}
	for _, id := range order {
		s := byTask[id]
		name := id
		if !s.Answerable {
			name += " †"
		}
		fmt.Fprintf(&out, "| %s | %d/%d | %.1f | %d | %d | %s |\n", name, s.Passes, s.Runs, s.meanCalls(), s.ToolErrors, s.meanTokens(), toolMix(s.Tools))
		total.Runs += s.Runs
		total.Passes += s.Passes
		total.ToolCalls += s.ToolCalls
		total.ToolErrors += s.ToolErrors
		total.Tokens += s.Tokens
		total.Cut += s.Cut
		total.MaxTurns += s.MaxTurns
	}
	fmt.Fprintf(&out, "| **All** | **%d/%d** | %.1f | %d | %d | |\n\n", total.Passes, total.Runs, total.meanCalls(), total.ToolErrors, total.meanTokens())
	out.WriteString("† A question the tools cannot answer; passing means the answer said so.\n\n")
	fmt.Fprintf(&out, "Tokens are input, output and cache tokens added up. Tool results cut by the harness at %d characters: %d. Attempts stopped at %d turns: %d.\n", maxResultChars, total.Cut, maxTurns, total.MaxTurns)
	out.WriteString(latencyTable(byTask))
	failing := false
	for _, id := range order {
		if s := byTask[id]; len(s.Failures) > 0 {
			if !failing {
				out.WriteString("\n## Failed attempts\n\n")
				failing = true
			}
			fmt.Fprintf(&out, "- %s: %s\n", id, strings.Join(s.Failures, "; "))
		}
	}
	if len(failures) > 0 {
		out.WriteString("\n## Attempts with no answer\n\n")
		for _, r := range failures {
			fmt.Fprintf(&out, "- %s rep %d: %s %s\n", r.Task, r.Rep, r.Status, r.Error)
		}
	}
	return out.String()
}

// latencyTable is how long the tools took to answer, per tool over every
// attempt: the number that differs most between a fixture collector and a
// live one, where four tools run a command on a node at the moment of the call.
func latencyTable(byTask map[string]*taskStats) string {
	all := map[string][]int64{}
	for _, s := range byTask {
		for name, millis := range s.Millis {
			all[name] = append(all[name], millis...)
		}
	}
	if len(all) == 0 {
		return ""
	}
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	var out strings.Builder
	out.WriteString("\n## Tool latency\n\n| Tool | Calls | Median ms | Max ms |\n|---|---|---|---|\n")
	for _, name := range names {
		millis := all[name]
		slices.Sort(millis)
		fmt.Fprintf(&out, "| %s | %d | %d | %d |\n", name, len(millis), millis[len(millis)/2], millis[len(millis)-1])
	}
	return out.String()
}

// compare sets two run directories side by side, per task.
func compare(beforeDir, afterDir string) (string, error) {
	before, err := readLines(filepath.Join(beforeDir, resultsFile))
	if err != nil {
		return "", err
	}
	after, err := readLines(filepath.Join(afterDir, resultsFile))
	if err != nil {
		return "", err
	}
	b, order := statsByTask(before)
	a, afterOrder := statsByTask(after)
	for _, id := range afterOrder {
		if !slices.Contains(order, id) {
			order = append(order, id)
		}
	}
	cell := func(s *taskStats) (string, string, string) {
		if s == nil {
			return "-", "-", "-"
		}
		return fmt.Sprintf("%d/%d", s.Passes, s.Runs), fmt.Sprintf("%.1f", s.meanCalls()), fmt.Sprintf("%d", s.meanTokens())
	}
	var out strings.Builder
	out.WriteString("| Task | Pass before | Pass after | Calls before | Calls after | Tokens before | Tokens after |\n|---|---|---|---|---|---|---|\n")
	totals := [2]taskStats{}
	for _, id := range order {
		bp, bc, bt := cell(b[id])
		ap, ac, at := cell(a[id])
		name := id
		if t, ok := taskByID(id); ok && !t.Answerable {
			name += " †"
		}
		fmt.Fprintf(&out, "| %s | %s | %s | %s | %s | %s | %s |\n", name, bp, ap, bc, ac, bt, at)
		for i, s := range []*taskStats{b[id], a[id]} {
			if s != nil {
				totals[i].Runs += s.Runs
				totals[i].Passes += s.Passes
				totals[i].ToolCalls += s.ToolCalls
				totals[i].Tokens += s.Tokens
			}
		}
	}
	bp, bc, bt := cell(&totals[0])
	ap, ac, at := cell(&totals[1])
	fmt.Fprintf(&out, "| **All** | **%s** | **%s** | %s | %s | %s | %s |\n", bp, ap, bc, ac, bt, at)
	return out.String(), nil
}

// regrade grades the answers saved in a run directory again, with the checks
// as they are now, and rewrites its result lines and summary. A check that
// was wrong can then be fixed without paying for the answers twice, and two
// runs are always compared under one version of the checks.
func regrade(dir string) error {
	names, err := filepath.Glob(filepath.Join(dir, "transcripts", "*.json"))
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("no transcripts in %s", dir)
	}
	sort.Strings(names)
	runs := []run{}
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		var r run
		if err := json.Unmarshal(data, &r); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if t, ok := taskByID(r.Task); ok && scored(r) {
			r.Grade = t.Check.grade(r.Answer)
		}
		runs = append(runs, r)
	}
	order := map[string]int{}
	for i, t := range tasks {
		order[t.ID] = i
	}
	sort.SliceStable(runs, func(i, j int) bool {
		if runs[i].Task != runs[j].Task {
			return order[runs[i].Task] < order[runs[j].Task]
		}
		return runs[i].Rep < runs[j].Rep
	})
	if err := writeRuns(dir, runs); err != nil {
		return err
	}
	summary, err := os.ReadFile(filepath.Join(dir, summaryFile))
	if err != nil {
		return err
	}
	fmt.Print(string(summary))
	return nil
}

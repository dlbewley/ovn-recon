// Command evals runs the OVN Recon MCP server's eval suite (ovn-recon-khy.7):
// realistic questions over the fixture corpus, answered by a model that picks
// among the server's tools, graded against answers read from the fixtures by
// hand. See README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const (
	defaultModel  = "claude-opus-5-5"
	defaultEffort = "medium"
	apiKeyEnv     = "ANTHROPIC_API_KEY"
)

// smokeTasks is the two-task check that the harness works end to end: one
// question with an answer, one without.
var smokeTasks = []string{"service-zones", "unanswerable-cluster-config"}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "list":
		list()
	case "run":
		err = runCommand(os.Args[2:])
	case "regrade":
		if len(os.Args) != 3 {
			printUsage()
			os.Exit(2)
		}
		err = regrade(os.Args[2])
	case "compare":
		if len(os.Args) != 4 {
			printUsage()
			os.Exit(2)
		}
		var table string
		if table, err = compare(os.Args[2], os.Args[3]); err == nil {
			fmt.Print(table)
		}
	default:
		printUsage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "evals:", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprint(os.Stderr, `usage:
  evals list                          the tasks, and what a run costs in requests
  evals run [flags]                   run tasks and write a run directory
  evals compare BEFORE_DIR AFTER_DIR  per-task table of two run directories
  evals regrade DIR                   grade a run directory's saved answers again with the current checks

run flags:
`)
	runFlags(&runOptions{}).PrintDefaults()
}

func list() {
	answerable := 0
	for _, t := range tasks {
		mark := " "
		if !t.Answerable {
			mark = "†"
		} else {
			answerable++
		}
		fmt.Printf("%s %-34s %s\n", mark, t.ID, t.Question)
	}
	fmt.Printf("\n%d tasks: %d with an answer, %d the tools cannot answer (†).\n", len(tasks), answerable, len(tasks)-answerable)
	fmt.Printf("smoke: %s\n", strings.Join(smokeTasks, ", "))
}

type runOptions struct {
	tasks     string
	reps      int
	label     string
	out       string
	model     string
	effort    string
	collector string
	fixtures  string
	parallel  int
}

func runFlags(o *runOptions) *flag.FlagSet {
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	flags.StringVar(&o.tasks, "tasks", "all", `task ids separated by commas, "all" or "smoke"`)
	flags.IntVar(&o.reps, "reps", 1, "attempts per task")
	flags.StringVar(&o.label, "label", "run", "name of this run, written on every row")
	flags.StringVar(&o.out, "out", "", "run directory (default results/<label>)")
	flags.StringVar(&o.model, "model", defaultModel, "Claude model id")
	flags.StringVar(&o.effort, "effort", defaultEffort, "output effort: low, medium, high, xhigh or max")
	flags.StringVar(&o.collector, "collector", "../bin/ovn-collector", "collector binary")
	flags.StringVar(&o.fixtures, "fixtures", "../fixtures", "the collector's fixtures directory")
	flags.IntVar(&o.parallel, "parallel", 4, "attempts in flight at once")
	return flags
}

func selectTasks(spec string) ([]task, error) {
	switch spec {
	case "all":
		return tasks, nil
	case "smoke":
		spec = strings.Join(smokeTasks, ",")
	}
	out := []task{}
	for _, id := range strings.Split(spec, ",") {
		t, ok := taskByID(strings.TrimSpace(id))
		if !ok {
			return nil, fmt.Errorf("no task %q. `evals list` names them", id)
		}
		out = append(out, t)
	}
	return out, nil
}

func runCommand(arguments []string) error {
	options := runOptions{}
	if err := runFlags(&options).Parse(arguments); err != nil {
		return err
	}
	selected, err := selectTasks(options.tasks)
	if err != nil {
		return err
	}
	if options.reps < 1 || options.parallel < 1 {
		return errors.New("reps and parallel must be at least 1")
	}
	if options.out == "" {
		options.out = filepath.Join("results", options.label)
	}
	// The key is read by the SDK from the environment and goes nowhere else:
	// not into a flag, a file or a log line.
	if os.Getenv(apiKeyEnv) == "" {
		return fmt.Errorf("%s is not set. Export it in your shell; the harness never stores it", apiKeyEnv)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	corpusDir, err := os.MkdirTemp("", "ovn-recon-evals-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(corpusDir)
	built, err := buildCorpus(options.fixtures, corpusDir)
	if err != nil {
		return err
	}
	collector, err := startCollector(ctx, options.collector, built)
	if err != nil {
		return err
	}
	defer collector.Stop()
	session, err := connectMCP(ctx, collector.URL)
	if err != nil {
		return err
	}
	defer session.Close()

	client := anthropic.NewClient(option.WithMaxRetries(4))
	a, err := newAgent(ctx, client, session, options.model, options.effort)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "%d tasks × %d attempts, model %s, effort %s, %d tools from %s\n", len(selected), options.reps, options.model, options.effort, len(a.tools), collector.URL)

	type job struct {
		t   task
		rep int
	}
	jobs := make(chan job)
	var (
		mu   sync.Mutex
		runs []run
		wg   sync.WaitGroup
	)
	for range options.parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				r := a.attempt(ctx, j.t, j.rep, options.label)
				mu.Lock()
				runs = append(runs, r)
				mu.Unlock()
				verdict := r.Grade.String()
				if !scored(r) {
					verdict = r.Status + " " + r.Error
				}
				fmt.Fprintf(os.Stderr, "%-34s rep %d  %d calls  %6d tokens  %s\n", r.Task, r.Rep, len(r.ToolCalls), r.Usage.Total(), verdict)
			}
		}()
	}
feed:
	for rep := 1; rep <= options.reps; rep++ {
		for _, t := range selected {
			select {
			case jobs <- job{t, rep}:
			case <-ctx.Done():
				break feed
			}
		}
	}
	close(jobs)
	wg.Wait()

	order := map[string]int{}
	for i, t := range tasks {
		order[t.ID] = i
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].Task != runs[j].Task {
			return order[runs[i].Task] < order[runs[j].Task]
		}
		return runs[i].Rep < runs[j].Rep
	})
	if err := writeRuns(options.out, runs); err != nil {
		return err
	}
	summary, err := os.ReadFile(filepath.Join(options.out, summaryFile))
	if err != nil {
		return err
	}
	fmt.Print(string(summary))
	fmt.Fprintf(os.Stderr, "\nwritten to %s\n", options.out)
	return ctx.Err()
}

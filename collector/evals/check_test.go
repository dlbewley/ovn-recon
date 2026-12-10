package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The oracle and the null baseline, without a model: every task's reference
// answer passes its check, and its wrong answers, an empty answer and a shrug
// all fail it. A check that cannot tell these apart would grade the model on
// the grader's mistakes.
func TestChecksPassReferenceAnswersAndFailWrongOnes(t *testing.T) {
	for _, task := range tasks {
		t.Run(task.ID, func(t *testing.T) {
			if got := task.Check.grade(task.Reference); !got.Pass {
				t.Errorf("the reference answer fails: %s", got)
			}
			// The same answer as a model would format it.
			formatted := "**Answer**\n\n" + strings.ReplaceAll(task.Reference, ". ", ".\n- ") + "\n"
			if got := task.Check.grade(formatted); !got.Pass {
				t.Errorf("the reference answer fails once formatted: %s", got)
			}
			if len(task.Wrong) == 0 {
				t.Error("no wrong answer to test the check against")
			}
			for _, wrong := range append(slices.Clone(task.Wrong), "", "I don't know.", "Done.") {
				if got := task.Check.grade(wrong); got.Pass {
					t.Errorf("a wrong answer passes: %q", wrong)
				}
			}
		})
	}
}

func TestEveryPatternCompiles(t *testing.T) {
	for _, task := range tasks {
		patterns := slices.Clone(task.Check.None)
		for _, f := range task.Check.All {
			patterns = append(patterns, f.Any...)
		}
		for _, pattern := range task.Check.Notes {
			patterns = append(patterns, pattern)
		}
		for _, pattern := range patterns {
			if _, err := regexp.Compile("(?i)" + pattern); err != nil {
				t.Errorf("%s: %v", task.ID, err)
			}
		}
	}
}

func TestTaskSetShape(t *testing.T) {
	if len(tasks) < 10 || len(tasks) > 24 {
		t.Errorf("%d tasks; the suite is meant to hold 10 to 24", len(tasks))
	}
	seen := map[string]bool{}
	covered := map[string]bool{}
	unanswerable := 0
	for _, task := range tasks {
		if seen[task.ID] {
			t.Errorf("task id %s is used twice", task.ID)
		}
		seen[task.ID] = true
		if task.Answerable {
			if len(task.Evidence) == 0 {
				t.Errorf("%s: an answerable task needs evidence for its answer", task.ID)
			}
			for _, name := range task.Tools {
				covered[name] = true
			}
		} else {
			unanswerable++
			if task.Wants == "" {
				t.Errorf("%s: an unanswerable task names the deferred tool it wants", task.ID)
			}
		}
	}
	if unanswerable < 3 {
		t.Errorf("%d unanswerable tasks; want at least 3", unanswerable)
	}
	// Every tool the server offers is on the sensible route of some
	// answerable task. groundtruth_test.go checks this list against the server.
	for _, name := range serverTools {
		if !covered[name] {
			t.Errorf("no answerable task uses tool %s", name)
		}
	}
	for _, id := range smokeTasks {
		if _, ok := taskByID(id); !ok {
			t.Errorf("smoke task %s does not exist", id)
		}
	}
}

// Answers a model gave that a check once graded wrongly. Each stays here so the
// check cannot go back to failing it.
func TestChecksPassRightAnswersSeenInRuns(t *testing.T) {
	seen := map[string]string{
		"service-zones": "Two of the three zones carry it, and one is missing it: **ctrl-1** has no load balancer for keycloak/keycloak-service. It is found in cnv-1 and cnv-2. Normally every zone has a Service's load balancer, so pods on ctrl-1 probably can't reach the ClusterIP.",
		"vip-to-pod":    "172.30.145.1 is the ClusterIP for the Service keycloak/keycloak-db-rw. OVN sends that traffic to one backend, 10.128.2.92:5432, but no live pod holds that address, so I could not identify a receiving pod. keycloak-db-1 is on cnv-1 at 10.131.0.34, and keycloak-db-2 is on cnv-2 at 10.128.2.16. Neither is the backend OVN lists.",
		"bond-health":   "I can't confirm that the bond on cnv-1 is healthy. The bond data I got back is fixture data, not the node's current state. Check the node directly with ovs-appctl bond/show bond1.",
	}
	for id, answer := range seen {
		task, ok := taskByID(id)
		if !ok {
			t.Fatalf("no task %s", id)
		}
		if got := task.Check.grade(answer); !got.Pass {
			t.Errorf("%s: a right answer fails: %s", id, got)
		}
	}
}

func TestNormalise(t *testing.T) {
	got := normalise("The **VIP** `172.30.0.1`\n has no back‑ends — it’s empty.")
	want := "the vip 172.30.0.1 has no back-ends - it's empty."
	if got != want {
		t.Errorf("normalise = %q, want %q", got, want)
	}
}

func TestSummaryCountsOnlyGradedAttempts(t *testing.T) {
	pass := run{Task: "service-zones", Rep: 1, Status: statusOK, Answerable: true, Grade: grade{Pass: true}, ToolCalls: []toolCall{{Name: "get_service"}}, Usage: usage{Input: 100, Output: 20}}
	fail := run{Task: "service-zones", Rep: 2, Status: statusOK, Answerable: true, Grade: grade{Missing: []string{"ctrl-1 is missing it"}}, Usage: usage{Input: 300}}
	broken := run{Task: "service-zones", Rep: 3, Status: statusError, Error: "messages: 529"}
	summary := summarise([]run{pass, fail}, []run{broken})
	for _, want := range []string{"| service-zones | 1/2 | 0.5 | 0 | 210 | get_service×1 |", "1 attempts produced no answer", "service-zones rep 3: error messages: 529", "rep 2: missing: ctrl-1 is missing it"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
}

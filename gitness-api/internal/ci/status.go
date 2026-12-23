package ci

import "slices"

// State is a job seen by the ones which wait for it.
type State struct {
	Status       string
	AllowFailure bool
}

// Status sums up the status of several jobs: of a stage, of a pipeline, or of the needs of
// a job (dag). It's empty without any job.
func Status(jobs []State, dag bool) string {
	seen := map[string]bool{}
	for _, j := range jobs {
		s := j.Status
		if j.AllowFailure {
			switch s {
			case "failed", "canceled":
				s = "warning"
			case "manual":
				s = "ignored"
			}
		}
		seen[s] = true
	}
	if len(seen) == 0 {
		return ""
	}
	only := func(names ...string) bool {
		n := 0
		for _, x := range names {
			if seen[x] {
				n++
			}
		}
		return n > 0 && n == len(seen)
	}
	switch {
	case dag && (seen["skipped"] || seen["ignored"]), only("skipped", "ignored"):
		return "skipped"
	case only("success", "skipped", "warning", "ignored"):
		return "success"
	case only("created", "warning", "ignored"):
		return "created"
	case only("preparing", "warning", "ignored"):
		return "preparing"
	case only("canceled", "success", "skipped", "warning", "ignored"):
		return "canceled"
	case only("pending", "created", "skipped", "warning", "ignored"):
		return "pending"
	case seen["running"], seen["pending"]:
		return "running"
	}
	for _, s := range []string{"waiting_for_resource", "waiting_for_callback", "manual", "scheduled", "preparing"} {
		if seen[s] {
			return s
		}
	}
	switch {
	case seen["created"]:
		return "running"
	case seen["canceling"]:
		return "canceling"
	}
	return "failed"
}

// Next says what becomes of a created job once what it waits for has a status: enqueue,
// skip, manual or delayed.
func Next(when, previous string, dag bool) string {
	ok := previous == "success" || previous == "skipped" && !dag
	switch when {
	case "on_failure":
		ok = previous == "failed"
	case "always":
		ok = slices.Contains([]string{"success", "failed", "skipped"}, previous)
	case "on_success", "manual", "delayed":
	default:
		ok = false
	}
	switch {
	case !ok:
		return "skip"
	case when == "manual", when == "delayed":
		return when
	}
	return "enqueue"
}

// Order sorts jobs after their needs. The names which aren't there are left out.
func Order(names []string, needs map[string][]string) []string {
	var out []string
	done := map[string]bool{}
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	var visit func(n string)
	visit = func(n string) {
		if done[n] || !known[n] {
			return
		}
		done[n] = true
		for _, x := range needs[n] {
			visit(x)
		}
		out = append(out, n)
	}
	for _, n := range names {
		visit(n)
	}
	return out
}

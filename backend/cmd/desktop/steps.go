package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// The orbit_browser Hermes plugin appends one JSON line per tool call the agent makes, and keeps a screenshot for
// browser steps, so a reply can show what the agent did.
const (
	stepsLogPath  = "/home/agent/.local/share/orbit/steps.jsonl"
	stepShotsPath = "/home/agent/.local/share/orbit/steps"
	maximumSteps  = 200
)

var stepIdentifier = regexp.MustCompile(`^[0-9a-f]{16}$`)

type agentStep struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Tool       string    `json:"tool"`
	Summary    string    `json:"summary"`
	Status     string    `json:"status,omitempty"`
	DurationMS int       `json:"durationMs,omitempty"`
	Shot       bool      `json:"shot,omitempty"`
}

// readSteps returns the most recent steps recorded at or after since, oldest first.
func readSteps(path string, since time.Time) ([]agentStep, error) {
	file, openError := os.Open(path)
	if os.IsNotExist(openError) {
		return []agentStep{}, nil
	}
	if openError != nil {
		return nil, openError
	}
	defer file.Close()
	steps := []agentStep{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 64*1024)
	for scanner.Scan() {
		var step agentStep
		if json.Unmarshal(scanner.Bytes(), &step) != nil || !stepIdentifier.MatchString(step.ID) || step.At.Before(since) {
			continue
		}
		steps = append(steps, step)
	}
	if len(steps) > maximumSteps {
		steps = steps[len(steps)-maximumSteps:]
	}
	return steps, scanner.Err()
}

func steps(w http.ResponseWriter, r *http.Request) {
	since, parseError := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since"))
	if parseError != nil {
		http.Error(w, "since must be an RFC 3339 time", 400)
		return
	}
	found, readError := readSteps(stepsLogPath, since)
	if readError != nil {
		http.Error(w, "steps unavailable", 500)
		return
	}
	reply(w, 200, found)
}

func stepShot(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !stepIdentifier.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, filepath.Join(stepShotsPath, id+".jpg"))
}

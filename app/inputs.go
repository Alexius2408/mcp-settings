package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// Button inputs: whole numbers the user types when pressing a button (see
// ActionInput). They are checked against min and max here and appended to the
// command as separate arguments, so no text ever reaches a command. Values of
// inputs marked "remember" are kept in ~/.config/mcp-settings/last-inputs.json
// to prefill the next time.

type inputView struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Min   int    `json:"min"`
	Max   int    `json:"max"`
	Value int    `json:"value"`
}

var lastInputsMu sync.Mutex

func lastInputsPath(p Paths) string { return filepath.Join(p.Config, "last-inputs.json") }

// key: connector id + "/" + action id → input name → value
func loadLastInputs(p Paths) map[string]map[string]int {
	out := map[string]map[string]int{}

	data, err := os.ReadFile(lastInputsPath(p))
	if err != nil {
		return out
	}

	if json.Unmarshal(data, &out) != nil {
		return map[string]map[string]int{}
	}

	return out
}

func saveLastInputs(p Paths, connector string, a Action, values map[string]int) error {
	remember := map[string]int{}

	for _, in := range a.Inputs {
		if in.Remember {
			remember[in.Name] = values[in.Name]
		}
	}

	if len(remember) == 0 {
		return nil
	}

	lastInputsMu.Lock()
	defer lastInputsMu.Unlock()

	all := loadLastInputs(p)
	all[connector+"/"+a.ID] = remember

	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(p.Config, 0o700); err != nil {
		return err
	}

	return writeTemp(p.Config, lastInputsPath(p), append(data, '\n'))
}

// inputViews returns the inputs of a button with the values to prefill.
func inputViews(p Paths, connector string, a Action) []inputView {
	if len(a.Inputs) == 0 {
		return nil
	}

	last := loadLastInputs(p)[connector+"/"+a.ID]
	out := make([]inputView, 0, len(a.Inputs))

	for _, in := range a.Inputs {
		v := in.Default

		if in.Remember {
			if lv, ok := last[in.Name]; ok && lv >= in.Min && lv <= in.Max {
				v = lv
			}
		}

		out = append(out, inputView{Name: in.Name, Label: in.Label, Min: in.Min, Max: in.Max, Value: v})
	}

	return out
}

// inputArgs checks the values sent with a button press and turns them into
// command arguments.
func inputArgs(a Action, values map[string]int) ([]string, error) {
	for name := range values {
		known := false

		for _, in := range a.Inputs {
			known = known || in.Name == name
		}

		if !known {
			return nil, fail(http.StatusBadRequest, "This button has no input %q.", name)
		}
	}

	args := make([]string, 0, len(a.Inputs))

	for _, in := range a.Inputs {
		v, ok := values[in.Name]
		if !ok {
			return nil, fail(http.StatusBadRequest, "%s is missing.", in.Label)
		}

		if v < in.Min || v > in.Max {
			return nil, fail(http.StatusBadRequest, "%s must be between %d and %d.", in.Label, in.Min, in.Max)
		}

		args = append(args, strconv.Itoa(v))
	}

	return args, nil
}

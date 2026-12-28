package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/starter"
	"github.com/vestahq/vesta/internal/units"
)

func init() {
	commands["try"] = command{usage: "try [RECIPE]", json: true, run: runTry,
		about: "Installs RECIPE (default: the first recipe vesta suggest lists), gives it an alias, starts it, sends one request through the endpoint and prints the answer and its speed."}
}

// tryClient is the Client whose key `vesta try` sends its one request with, so telemetry marks it.
const tryClient = "try"

// tryPrompt is the one request. It is short so that the answer comes soon after the model is ready.
const tryPrompt = "In one short sentence, say what you are and that you are running locally."

// tryReply is what `try --json` prints.
type tryReply struct {
	Recipe  string  `json:"recipe"`
	Alias   string  `json:"alias"`
	Answer  string  `json:"answer"`
	Tokens  int     `json:"tokens"`
	Seconds float64 `json:"seconds"`
	TPS     float64 `json:"tps"`
}

// runTry installs RECIPE (default: the first `vesta suggest` gives), gives it an alias, starts it, sends one request
// through the endpoint and prints the answer and its speed. It needs the daemon, for install and up.
func runTry(args []string, out io.Writer) error {
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return usageErr("try", "")
	}
	h, _, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	steps := out
	if jsonOut {
		steps = io.Discard
	}
	var recipeID string
	if len(args) == 1 {
		r, err := aliasRecipe(cat, h, args[0])
		if err != nil {
			return fmt.Errorf("try: %w", err)
		}
		recipeID = r.ID
	} else {
		in, err := starterInput(h, cat)
		if err != nil {
			return err
		}
		res := starter.Select(in, starter.Options{N: 1})
		if len(res.Picks) == 0 {
			msg := "no recipe qualifies as a first model: " + res.Why
			if c := res.Closest; c != nil {
				msg += "\nclosest: " + c.Recipe + " (" + c.Reason + ")"
			}
			return errors.New(msg + "\nnext: vesta suggest --all lists every recipe with its reason; vesta try RECIPE tries one anyway")
		}
		p := res.Picks[0]
		dl := "installed"
		if !p.Installed {
			dl = "downloads " + units.Bytes(p.Download)
		}
		fmt.Fprintf(steps, "trying %s (%s, %.0f tok/s proven on this card)\n", p.Recipe, dl, p.TPS)
		recipeID = p.Recipe
	}
	if err := runInstall([]string{recipeID}, steps); err != nil {
		return err
	}
	alias := cat.AliasFor(recipeID)
	if alias == "" {
		if err := aliasAdd(steps, "", recipeID); err != nil {
			return err
		}
		r, _ := aliasRecipe(cat, h, recipeID)
		alias = r.Model
	}
	if err := runUp([]string{recipeID}, steps); err != nil {
		return err
	}
	key, err := tryKey()
	if err != nil {
		return err
	}
	rep, err := askWithRetry(clients.EndpointBase(h.Listen), key, alias, tryWait)
	if err != nil {
		return fmt.Errorf("try: %s is up, but the request failed: %w", alias, err)
	}
	rep.Recipe, rep.Alias = recipeID, alias
	if jsonOut {
		return printJSON(out, rep)
	}
	fmt.Fprintf(out, "\n%s\n\n%d tokens in %.1f s, %.1f tok/s (prompt included), as %s\n", rep.Answer, rep.Tokens, rep.Seconds, rep.TPS, alias)
	fmt.Fprintf(out, "next: vesta clients sync writes it into your Harnesses' configs\n")
	return nil
}

// tryKey is the key of the Client `try`, which it makes when this Host has none.
func tryKey() (string, error) {
	path := clients.KeyPath(config.ConfigDir(), tryClient)
	if key, err := fleet.ReadKey(path); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var reply struct {
		KeyPath string `json:"key_path"`
	}
	if err := call(http.MethodPost, "/clients", map[string]string{"name": tryClient, "harness": "other"}, &reply); err != nil {
		return "", fmt.Errorf("making the Client %s: %w", tryClient, err)
	}
	return fleet.ReadKey(reply.KeyPath)
}

// tryWait is how long the request is retried while the endpoint does not yet know the new alias: the daemon reads a
// Cookbook commit within catalogEvery.
var tryWait = catalogEvery + 5*time.Second

// askWithRetry asks once, and again every second while the endpoint answers 404 (the alias is not loaded yet) for up
// to wait.
func askWithRetry(base, key, model string, wait time.Duration) (tryReply, error) {
	deadline := time.Now().Add(wait)
	for {
		rep, status, err := ask(base, key, model)
		if status != http.StatusNotFound || time.Now().After(deadline) {
			return rep, err
		}
		time.Sleep(time.Second)
	}
}

// askTimeout is how long ask waits for the answer.
const askTimeout = 5 * time.Minute

// ask sends the one chat request to base and times it. status is the HTTP status, 0 when none came.
func ask(base, key, model string) (rep tryReply, status int, err error) {
	body, _ := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": tryPrompt}},
		"max_tokens": 400,
		"stream":     false,
	})
	ctx, cancel := context.WithTimeout(context.Background(), askTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return rep, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			// The model is up and still answering: on a CPU evaluation Host or a busy card a first answer can take this long.
			err = fmt.Errorf("no answer within %s; it is still running, so vesta try asks it again", duration.Short(askTimeout))
		}
		return rep, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	elapsed := time.Since(start)
	if err != nil {
		return rep, resp.StatusCode, err
	}
	if resp.StatusCode != http.StatusOK {
		return rep, resp.StatusCode, fmt.Errorf("the endpoint answered %s: %s", resp.Status, errLine(string(raw), 200))
	}
	var r struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Choices) == 0 {
		return rep, resp.StatusCode, fmt.Errorf("the endpoint's reply is not a chat completion: %s", errLine(string(raw), 200))
	}
	m := r.Choices[0].Message
	rep.Answer = strings.TrimSpace(m.Content)
	if rep.Answer == "" {
		rep.Answer = strings.TrimSpace(m.Reasoning)
	}
	if rep.Answer == "" {
		return rep, resp.StatusCode, errors.New("the model answered with no text")
	}
	rep.Tokens, rep.Seconds = r.Usage.Completion, elapsed.Seconds()
	if rep.Tokens > 0 && rep.Seconds > 0 {
		rep.TPS = float64(rep.Tokens) / rep.Seconds
	}
	return rep, resp.StatusCode, nil
}

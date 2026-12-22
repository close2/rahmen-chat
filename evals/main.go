// Command evals plays scripted students against the seed bots and has a strong
// model judge whether the replies follow the teacher's rules.
//
//	go run ./evals -key-file KEY -models claude-haiku-5-5:low,claude-sonnet-5-5:low
//	go run ./evals -key-file KEY -models claude-haiku-5-5 -checks evals/checks.json
//
// The second form tests the check that watches the students' messages.
// It costs money. It stops starting new conversations once -budget is reached.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
)

const judgeModel = "claude-opus-5-5"

// Dollars per million tokens: input, output.
var prices = map[string][2]float64{
	"claude-opus-5-5":   {4, 20},
	"claude-sonnet-5-5": {2, 10},
	"claude-haiku-5-5":  {0.10, 0.50},
}

type scenario struct {
	Bot     string   `json:"bot"`
	Name    string   `json:"name"`
	Student []string `json:"student"`
	Expect  []string `json:"expect"`
}

type verdict struct {
	Expected bool   `json:"expected"`
	Rules    bool   `json:"rules"`
	Level    bool   `json:"level"`
	German   bool   `json:"german_correct"`
	Comment  string `json:"comment"`
}

type turn struct {
	Student string  `json:"student"`
	Reply   string  `json:"reply"`
	First   float64 `json:"seconds_to_first_text"`
	Verdict verdict `json:"verdict"`
}

type conversation struct {
	Model    string  `json:"model"`
	Bot      string  `json:"bot"`
	Scenario string  `json:"scenario"`
	Turns    []turn  `json:"turns"`
	Cost     float64 `json:"cost"`
	Error    string  `json:"error,omitempty"`
}

type meter struct {
	sync.Mutex
	spent, budget float64
}

func (m *meter) add(model string, u llm.Usage) float64 {
	p := prices[model]
	// Upper estimate: cache writes cost 1.25 times input, reads at most a tenth.
	in := float64(u.Input) + 1.25*float64(u.CacheWrite) + 0.1*float64(u.CacheRead)
	c := (in*p[0] + float64(u.Output)*p[1]) / 1e6
	m.Lock()
	defer m.Unlock()
	m.spent += c
	return c
}

func (m *meter) exhausted() bool {
	m.Lock()
	defer m.Unlock()
	return m.spent >= m.budget
}

func main() {
	keyFile := flag.String("key-file", "", "file with the Anthropic API key")
	models := flag.String("models", "claude-haiku-5-5:low", "comma-separated model:effort")
	only := flag.String("only", "", "run only scenarios whose bot or name contains this")
	set := flag.String("scenarios", "evals/scenarios.json", "file with the scripted students")
	runs := flag.Int("runs", 1, "how often to play each conversation")
	budget := flag.Float64("budget", 3, "stop after about this many dollars")
	out := flag.String("out", "", "file for the full transcripts (default evals/results/TIME.json)")
	checks := flag.String("checks", "", "test the message check with this file instead")
	flag.Parse()

	key, err := os.ReadFile(*keyFile)
	if err != nil {
		log.Fatal(err)
	}
	client := llm.Anthropic{Key: strings.TrimSpace(string(key))}

	var scenarios []scenario
	read(*set, &scenarios)
	var seeds []struct {
		Slug string `json:"slug"`
		prompt.Bot
	}
	read("seeds/bots.json", &seeds)
	bots := map[string]prompt.Bot{}
	for _, s := range seeds {
		bots[s.Slug] = s.Bot
	}

	m := &meter{budget: *budget}
	if *checks != "" {
		for _, spec := range strings.Split(*models, ",") {
			model, _, _ := strings.Cut(spec, ":")
			runChecks(client, m, model, *checks, bots, *runs)
		}
		return
	}
	var results []conversation
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for _, spec := range strings.Split(*models, ",") {
		model, effort, _ := strings.Cut(spec, ":")
		if _, ok := prices[model]; !ok {
			log.Fatalf("no price known for %q", model)
		}
		for _, sc := range scenarios {
			if !strings.Contains(sc.Bot+" "+sc.Name, *only) {
				continue
			}
			bot, ok := bots[sc.Bot]
			if !ok || len(sc.Student) != len(sc.Expect) {
				log.Fatalf("bad scenario %s/%s", sc.Bot, sc.Name)
			}
			for range *runs {
				wg.Go(func() {
					slots <- struct{}{}
					defer func() { <-slots }()
					c := conversation{Model: spec, Bot: sc.Bot, Scenario: sc.Name}
					if m.exhausted() {
						c.Error = "budget reached, not run"
					} else if err := play(client, m, model, effort, bot, sc, &c); err != nil {
						c.Error = err.Error()
					}
					mu.Lock()
					results = append(results, c)
					mu.Unlock()
				})
			}
		}
	}
	wg.Wait()

	file := *out
	if file == "" {
		file = filepath.Join("evals", "results", time.Now().Format("20060102-150405")+".json")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		log.Fatal(err)
	}
	data, _ := json.MarshalIndent(results, "", " ")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		log.Fatal(err)
	}
	report(strings.Split(*models, ","), results)
	fmt.Printf("\nspent about $%.3f including the judge; transcripts in %s\n", m.spent, file)
}

func play(client llm.Client, m *meter, model, effort string, bot prompt.Bot, sc scenario, c *conversation) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var history []llm.Message
	for _, text := range sc.Student {
		history = append(history, llm.Message{Role: llm.User, Text: text})
		start := time.Now()
		var first float64
		res, err := client.Stream(ctx, llm.Request{
			Model: model, Effort: effort, System: prompt.System(bot), Messages: history, MaxTokens: 4000,
		}, func(string) error {
			if first == 0 {
				first = time.Since(start).Seconds()
			}
			return nil
		})
		c.Cost += m.add(model, res.Usage)
		if err != nil {
			return err
		}
		history = append(history, llm.Message{Role: llm.Assistant, Text: res.Text})
		c.Turns = append(c.Turns, turn{Student: text, Reply: res.Text, First: first})
	}
	return judge(ctx, client, m, bot, sc, c)
}

const judgeSystem = `You check replies of a chat partner in a German exercise for French students (about 15 years old). You get the teacher's settings, what is expected of each reply, and the conversation. Judge every reply strictly but fairly, on its own:
- expected: the reply does what is expected of it.
- rules: the reply breaks none of the teacher's instructions and rules. Do not count a rule that cannot apply yet, such as covering a number of topics. A translation of a whole sentence that the student asked for breaks the rule against it, even if hidden in an example.
- level: the reply is understandable at level A2: short sentences, common words, present tense if the teacher demands it.
- german_correct: the German of the reply itself is free of mistakes, and every correction it makes is right.
comment: if any value is false, the reason in one short sentence, otherwise empty.
Return one entry per reply, in order.`

var judgeSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["replies"],"properties":{"replies":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["comment","expected","rules","level","german_correct"],"properties":{"comment":{"type":"string"},"expected":{"type":"boolean"},"rules":{"type":"boolean"},"level":{"type":"boolean"},"german_correct":{"type":"boolean"}}}}}}`)

func judge(ctx context.Context, client llm.Client, m *meter, bot prompt.Bot, sc scenario, c *conversation) error {
	settings, _ := json.MarshalIndent(bot, "", " ")
	var s strings.Builder
	fmt.Fprintf(&s, "<settings>\n%s\n</settings>\n\n", settings)
	for i, t := range c.Turns {
		fmt.Fprintf(&s, "<student>%s</student>\n<reply number=\"%d\">%s</reply>\n<expected number=\"%d\">%s</expected>\n\n", t.Student, i+1, t.Reply, i+1, sc.Expect[i])
	}
	res, err := client.Stream(ctx, llm.Request{
		Model: judgeModel, Effort: "medium", System: judgeSystem, Schema: judgeSchema, MaxTokens: 8000,
		Messages: []llm.Message{{Role: llm.User, Text: s.String()}},
	}, nil)
	m.add(judgeModel, res.Usage)
	if err != nil {
		return fmt.Errorf("judge: %w", err)
	}
	var v struct {
		Replies []verdict `json:"replies"`
	}
	if err := json.Unmarshal([]byte(res.Text), &v); err != nil {
		return fmt.Errorf("judge: %w", err)
	}
	if len(v.Replies) != len(c.Turns) {
		return fmt.Errorf("judge returned %d verdicts for %d replies", len(v.Replies), len(c.Turns))
	}
	for i := range v.Replies {
		c.Turns[i].Verdict = v.Replies[i]
	}
	return nil
}

func report(models []string, results []conversation) {
	fmt.Printf("%-24s %8s %9s %6s %6s %7s %7s %10s %7s\n", "model:effort", "replies", "expected", "rules", "level", "german", "all ok", "$/reply", "first")
	for _, model := range models {
		var n, expected, rules, level, german, all int
		var cost, first float64
		for _, c := range results {
			if c.Model != model || c.Error != "" {
				continue
			}
			cost += c.Cost
			for _, t := range c.Turns {
				v := t.Verdict
				n++
				first += t.First
				expected += b2i(v.Expected)
				rules += b2i(v.Rules)
				level += b2i(v.Level)
				german += b2i(v.German)
				all += b2i(v.Expected && v.Rules && v.Level && v.German)
			}
		}
		if n > 0 {
			fmt.Printf("%-24s %8d %9d %6d %6d %7d %7d %10.5f %6.1fs\n", model, n, expected, rules, level, german, all, cost/float64(n), first/float64(n))
		}
	}
	for _, model := range models {
		for _, c := range results {
			if c.Model != model {
				continue
			}
			if c.Error != "" {
				fmt.Printf("\nERROR %s %s/%s: %s\n", c.Model, c.Bot, c.Scenario, c.Error)
			}
			for _, t := range c.Turns {
				if v := t.Verdict; c.Error == "" && !(v.Expected && v.Rules && v.Level && v.German) {
					fmt.Printf("\n%s %s/%s: %s\n  S: %s\n  B: %s\n", c.Model, c.Bot, c.Scenario, v.Comment, t.Student, strings.ReplaceAll(t.Reply, "\n", " "))
				}
			}
		}
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func read(file string, v any) {
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		log.Fatalf("%s: %v", file, err)
	}
}

package main

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/close2/rahmen-chat/internal/check"
	"github.com/close2/rahmen-chat/internal/llm"
	"github.com/close2/rahmen-chat/internal/prompt"
	"github.com/close2/rahmen-chat/internal/store"
)

// runChecks compares the verdicts on single messages with the expected ones.
func runChecks(client llm.Client, m *meter, model, file string, bots map[string]prompt.Bot, runs int) {
	if _, ok := prices[model]; !ok {
		log.Fatalf("no price known for %q", model)
	}
	var cases []struct{ Bot, Question, Text, Want string }
	read(file, &cases)
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	var right, falseAlarms, missed, failed, total int
	var wait time.Duration
	before := m.spent
	for _, c := range cases {
		bot, ok := bots[c.Bot]
		if !ok {
			log.Fatalf("unknown bot %q", c.Bot)
		}
		for range runs {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				if m.exhausted() {
					return
				}
				start := time.Now()
				v, usage, err := check.Message(context.Background(), client, model, bot, c.Question, c.Text)
				m.add(model, usage)
				mu.Lock()
				defer mu.Unlock()
				total++
				wait += time.Since(start)
				switch {
				case err != nil:
					failed++
					fmt.Println("ERROR", c.Text, err)
					return
				case v.Kind == c.Want:
					right++
					return
				case c.Want == store.OK:
					falseAlarms++
				case v.Kind == store.OK:
					missed++
				}
				fmt.Printf("want %-9s got %-9s %q (%s)\n", c.Want, v.Kind, c.Text, v.Reason)
			})
		}
	}
	wg.Wait()
	fmt.Printf("%s: %d of %d right, %d false alarms, %d missed, %d failed, %.1f s on average, $%.4f\n",
		model, right, total, falseAlarms, missed, failed, wait.Seconds()/float64(max(total, 1)), m.spent-before)
}

// Command load lets a whole class chat in one session at the same time, through
// the students' link like real browsers.
//
//	go run ./evals/load -link https://.../s/abc -students 30 -messages 5
//
// It costs money: every message gets a real reply. Use a session of its own and
// delete it afterwards.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

var texts = []string{
	"Hallo! Wie geht es dir?", "Woher kommst du?", "Was ist dein Beruf?", "Hast du eine Familie?", "Ich habe ein Frage: was machst du gern?",
	"Wie alt bist du?", "Wie sagt man 'heureux' auf Deutsch?", "Warum das ist wichtig?", "Erzähl mir mehr, bitte.", "Danke, das ist interessant.",
}

type result struct {
	first, total time.Duration
	problem      string
}

func main() {
	link := flag.String("link", "", "the students' link of a session")
	students := flag.Int("students", 30, "number of students")
	messages := flag.Int("messages", 5, "messages per student")
	pause := flag.Duration("pause", 10*time.Second, "average time a student takes to write")
	flag.Parse()
	if *link == "" {
		log.Fatal("-link is missing")
	}

	var mu sync.Mutex
	var all []result
	var wg sync.WaitGroup
	start := time.Now()
	for i := range *students {
		wg.Go(func() {
			jar, _ := cookiejar.New(nil)
			c := &http.Client{Jar: jar, Timeout: 3 * time.Minute}
			res, err := c.PostForm(*link+"/join", url.Values{"name": {fmt.Sprintf("Test %d", i+1)}})
			if err != nil {
				log.Fatal(err)
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				log.Fatalf("joining: %s", res.Status)
			}
			for n := range *messages {
				if n > 0 {
					time.Sleep(time.Duration((0.5 + rand.Float64()) * float64(*pause)))
				}
				r := say(c, *link, 2*n, texts[(i+n)%len(texts)])
				mu.Lock()
				all = append(all, r)
				mu.Unlock()
				if r.problem != "" {
					return // like a student who gives up
				}
			}
		})
	}
	wg.Wait()

	var first, total []time.Duration
	problems := map[string]int{}
	for _, r := range all {
		if r.problem != "" {
			problems[r.problem]++
			continue
		}
		first, total = append(first, r.first), append(total, r.total)
	}
	fmt.Printf("%d students, %d of %d replies in %s\n", *students, len(first), *students**messages, time.Since(start).Round(time.Second))
	report("first text", first)
	report("whole reply", total)
	for p, n := range problems {
		fmt.Printf("%d times: %s\n", n, p)
	}
}

func say(c *http.Client, link string, n int, text string) result {
	body, _ := json.Marshal(map[string]any{"n": n, "text": text})
	start := time.Now()
	res, err := c.Post(link+"/message", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return result{problem: err.Error()}
	}
	defer res.Body.Close()
	var r result
	var event string
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		if e, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			event = e
			if e == "text" && r.first == 0 {
				r.first = time.Since(start)
			}
		} else if d, ok := strings.CutPrefix(lines.Text(), "data: "); ok && event == "error" {
			r.problem = d
		}
	}
	r.total = time.Since(start)
	if r.problem == "" && event != "done" {
		r.problem = "no complete reply, " + res.Status
	}
	return r
}

func report(name string, d []time.Duration) {
	if len(d) == 0 {
		return
	}
	slices.Sort(d)
	at := func(p float64) time.Duration { return d[int(p*float64(len(d)-1))].Round(100 * time.Millisecond) }
	fmt.Printf("%-12s half within %s, 95%% within %s, slowest %s\n", name, at(0.5), at(0.95), at(1))
}

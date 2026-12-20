// Command cache-probe measures how one provider line caches pogo's requests:
// which changes to a request keep its cached prefix and which throw it away.
//
// It sends the same request again and again, changing one thing each time —
// a line at the end of the system prompt, one more tool, one word of a tool's
// description, an old tool result cleared — with max_tokens 1, and reads the
// provider's own report of how much of each prompt came from cache. From that
// it works out the order the provider lays the request out in, and answers the
// two questions the decision not to add a dispatch tool rests on
// (docs/sota-program.md §6, decision 2): what a cached token costs against a
// fresh one on this line, and whether appending a tool at the end of the list
// makes the provider read the whole history again.
//
// It makes real model calls and is meant to be run on purpose, by whoever
// holds the line: without -send it only prints what it would send. The key is
// read from the environment variable the provider configuration names
// (key_env), never from a flag, and is never printed. README.md says how to
// run it and how to read the result.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

type options struct {
	providers, model, jsonOut string
	rounds, historyKB         int
	maxTokens                 int64
	pause                     time.Duration
	priceInput, priceCached   float64
	send                      bool
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "cache-probe:", err)
		os.Exit(1)
	}
}

func parseFlags() (options, error) {
	var o options
	flag.StringVar(&o.providers, "providers", "", "provider configuration; defaults to POGO_CONFIG, then ~/.pogo/providers.json")
	flag.StringVar(&o.model, "model", "", "model ID from the provider configuration (required)")
	flag.IntVar(&o.rounds, "rounds", 2, "how many times to run the whole sequence (1 to 10), each with a prefix of its own")
	flag.DurationVar(&o.pause, "pause", 3*time.Second, "wait between two requests; some providers take seconds to store a prefix")
	flag.IntVar(&o.historyKB, "history-kb", 24, "how much the request's history of file reads holds, in KB (4 to 256)")
	flag.Int64Var(&o.maxTokens, "max-tokens", 1, "max_tokens of every request; raise it only for a model that refuses 1")
	flag.Float64Var(&o.priceInput, "price-input", 0, "this line's price per million uncached prompt tokens, in any unit; overrides the configuration's price")
	flag.Float64Var(&o.priceCached, "price-cached", -1, "this line's price per million cached prompt tokens, same unit; 0 means cached reads are free")
	flag.StringVar(&o.jsonOut, "json", "", "also write the full result, every sample included, to this file")
	flag.BoolVar(&o.send, "send", false, "actually send the requests; without it the probe prints what it would send and exits")
	flag.Parse()
	switch {
	case o.model == "":
		return o, errors.New("usage: cache-probe -model ID [-providers FILE] [-rounds N] [-pause D] [-json FILE] [-send]")
	case o.rounds < 1 || o.rounds > 10:
		return o, errors.New("-rounds must be between 1 and 10")
	case o.historyKB < 4 || o.historyKB > 256:
		return o, errors.New("-history-kb must be between 4 and 256")
	case o.maxTokens < 1:
		return o, errors.New("-max-tokens must be at least 1")
	case o.pause < 0:
		return o, errors.New("-pause must not be negative")
	case (o.priceInput > 0) != (o.priceCached >= 0):
		return o, errors.New("-price-input and -price-cached go together")
	}
	return o, nil
}

func run() error {
	o, err := parseFlags()
	if err != nil {
		return err
	}
	if o.providers != "" {
		if err := os.Setenv(config.PathEnv, o.providers); err != nil {
			return err
		}
	}
	if _, err := config.Load(); err != nil {
		return err
	}
	cfg, err := config.Resolve(o.model)
	if err != nil {
		return err
	}
	price := cfg.Price
	priceSource := " providers.json 的 price"
	if o.priceInput > 0 {
		price, priceSource = &llm.Price{Input: o.priceInput, CacheRead: o.priceCached}, "命令行参数"
	}
	if price == nil {
		priceSource = ""
	}

	if !o.send {
		printPlan(o, cfg)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := probe(ctx, o, cfg, price, priceSource, func(line string) { fmt.Fprintln(os.Stderr, line) })
	if err != nil {
		return err
	}
	fmt.Print(report.text())
	if o.jsonOut != "" {
		if err := os.WriteFile(o.jsonOut, report.json(), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// endpointHost is the part of a base URL worth printing: the host says which
// line it is, and a path or query might carry something that should not be
// shown.
func endpointHost(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "(unparsed)"
	}
	return u.Host
}

func printPlan(o options, cfg config.Resolved) {
	base := baseRequest("plan", o.historyKB<<10)
	lb := measureLayers(base)
	perRequest := (lb.Tools + lb.System + lb.Messages) / llm.BytesPerToken
	requests := o.rounds * len(steps)
	fmt.Printf("Would probe %s at %s (provider %s), sending %d requests: %d rounds of %d steps, %s apart.\n",
		cfg.Model, endpointHost(cfg.BaseURL), cfg.Provider, requests, o.rounds, len(steps), o.pause)
	fmt.Printf("Each request is about %d prompt tokens by pogo's estimate (tools %d bytes in %d declarations, system prompt %d, history %d) and asks for at most %d output tokens.\n",
		perRequest, lb.Tools, len(base.tools), lb.System, lb.Messages, o.maxTokens)
	fmt.Printf("About %d prompt tokens in all, most of them served from cache if the line caches.\n", perRequest*requests)
	fmt.Println("Nothing was sent. Add -send to run it.")
}

// sample is one request and what came back.
type sample struct {
	Round int    `json:"round"`
	Step  string `json:"step"`
	usageReport
	RequestBytes int64  `json:"request_bytes"`
	Status       int    `json:"status,omitempty"`
	TTFTMS       int64  `json:"ttft_ms,omitempty"`
	Error        string `json:"error,omitempty"`
}

// probe runs the rounds against one resolved line and reads the result.
func probe(ctx context.Context, o options, cfg config.Resolved, price *llm.Price, priceSource string, progress func(string)) (*probeReport, error) {
	rec := &recorder{next: http.DefaultTransport}
	http.DefaultTransport = rec
	defer func() { http.DefaultTransport = rec.next }()

	client := llm.New(llm.Options{
		BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model, Headers: cfg.Headers,
		ExtraBody: cfg.ExtraBody, Compatibility: cfg.Compatibility, MaxTokens: o.maxTokens,
		// No retries: a retried request is a second request, and its cache
		// figure would be read as the first's.
		MaxRetries: -1, Timeout: 3 * time.Minute,
	})

	r := &probeReport{
		Model: cfg.Model, Endpoint: endpointHost(cfg.BaseURL), Provider: cfg.Provider,
		Compatibility: compatibilityText(cfg.Compatibility), Rounds: o.rounds, PauseMS: o.pause.Milliseconds(),
		MaxTokens: o.maxTokens, HistoryKB: o.historyKB, StartedAt: time.Now().Format(time.RFC3339),
	}
	if price != nil {
		r.Price = &priceInfo{Input: price.Input, CacheRead: price.CacheRead, Source: priceSource}
	}
	first := true
	for round := 1; round <= o.rounds; round++ {
		base := baseRequest(nonce(), o.historyKB<<10)
		if round == 1 {
			r.Layers, r.Tools = measureLayers(base), len(base.tools)
		}
		for _, s := range steps {
			if !first && o.pause > 0 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(o.pause):
				}
			}
			first = false
			req := s.build(base)
			resp, err := client.Stream(ctx, req.system, req.history, req.tools, nil)
			smp := sample{Round: round, Step: s.name, TTFTMS: resp.Timing.TTFT.Milliseconds()}
			if ex := rec.take(); ex != nil {
				smp.RequestBytes, smp.Status = ex.requestBytes, ex.status
				smp.usageReport = parseReply(ex.body.Bytes())
			}
			if err != nil {
				smp.Error = err.Error()
			}
			r.Samples = append(r.Samples, smp)
			if progress != nil {
				progress(progressLine(smp))
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
	}
	r.read()
	return r, nil
}

func progressLine(s sample) string {
	if s.Error != "" {
		return fmt.Sprintf("round %d %-16s failed: %s", s.Round, s.Step, s.Error)
	}
	if s.Field == "" {
		return fmt.Sprintf("round %d %-16s prompt %6d, no cache figure in the reply", s.Round, s.Step, s.Prompt)
	}
	return fmt.Sprintf("round %d %-16s prompt %6d, cached %6d", s.Round, s.Step, s.Prompt, s.Cached)
}

func compatibilityText(c llm.Compatibility) string {
	if c.ToolCalls == "" || c.ToolCalls == "native" {
		return "native tool calls"
	}
	return "tools written into the prompt (" + c.ToolCalls + ")"
}

func nonce() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

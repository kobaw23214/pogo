package webdeps

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"net/http"
	"net/url"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const maxProbe = 16 << 20

// test finds out whether a repository answers as one of its kind does, and
// whether its files can be got: they are often somewhere else.
func (p *Proxy) test(ctx context.Context, up *upstream) api.Check {
	started := time.Now()
	check := repositories[up.kind].probe(ctx, p, up)
	check.At = p.opts.now().UTC()
	check.Milliseconds = time.Since(started).Milliseconds()
	check.Message = printable(check.Message)
	check.Host = printable(check.Host)
	return check
}

// tryPage gets something that a repository of the kind usually has.
func (p *Proxy) tryPage(ctx context.Context, up *upstream, target *url.URL, accept string) ([]byte, *http.Response, *failure) {
	ctx, cancel := context.WithTimeout(ctx, p.limits.test)
	defer cancel()
	res, f := up.get(ctx, http.MethodGet, target, http.Header{"Accept": {accept}})
	if f != nil {
		return nil, nil, f
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, nil, up.judge(res)
	}
	var raw bytes.Buffer
	if _, err := io.Copy(&raw, io.LimitReader(res.Body, maxProbe+1)); err != nil {
		return nil, nil, up.explain(ctx, err, hostName(res.Request.URL))
	}
	if raw.Len() > maxProbe {
		return nil, nil, up.badAnswer(res.Request.URL, "it sent more than was to be expected")
	}
	return raw.Bytes(), res, nil
}

// tryFile finds out where a file is, but does not read it. That the repository
// has not got this one means nothing.
func (p *Proxy) tryFile(ctx context.Context, up *upstream, target *url.URL) api.Check {
	ctx, cancel := context.WithTimeout(ctx, p.limits.test)
	defer cancel()
	res, f := up.get(ctx, http.MethodGet, target, http.Header{"Accept": {"*/*"}, "Accept-Encoding": {"identity"}})
	if f == nil {
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			f = up.judge(res)
		}
	}
	if f != nil && !f.gone() {
		return checkOf(f)
	}
	return api.Check{OK: true, Code: api.CheckOK}
}

// tryRoot is for a repository that has not got what most have, as one may that
// has nothing but a company's own. Whether it is one is sure only if the kind
// has something that nothing else has.
func (p *Proxy) tryRoot(ctx context.Context, up *upstream, target *url.URL, sure bool) api.Check {
	ctx, cancel := context.WithTimeout(ctx, p.limits.test)
	defer cancel()
	res, f := up.get(ctx, http.MethodGet, target, http.Header{"Accept": {"*/*"}})
	if f != nil {
		return checkOf(f)
	}
	res.Body.Close()
	host := hostName(res.Request.URL)
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return api.Check{Code: api.CheckNotFound, Host: host, Status: res.StatusCode, Message: "there is nothing at this address"}
	case res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
		return checkOf(up.judge(res))
	}
	return api.Check{
		OK: sure && res.StatusCode == http.StatusOK, Code: api.CheckAnswers, Host: host, Status: res.StatusCode,
		Message: "it answers, but has not got what most repositories of this kind have: look at the address, unless it has nothing but your own",
	}
}

// checkOf is what a failure means for a connection test.
func checkOf(f *failure) api.Check {
	code := map[string]string{
		api.ProblemUnauthorized: api.CheckUnauthorized, api.ProblemFileHost: api.CheckFileHost, api.ProblemAddress: api.CheckAddress,
		api.ProblemDNS: api.CheckDNS, api.ProblemTimeout: api.CheckTimeout, api.ProblemUnreachable: api.CheckUnreachable,
		api.ProblemTLS: api.CheckTLS, api.ProblemBadAnswer: api.CheckNotRepository,
	}[f.code]
	check := api.Check{Code: cmp.Or(code, api.CheckError), Message: cmp.Or(f.detail, f.text), Host: f.host, Status: f.got}
	if f.lacks != "" {
		check.MissingHosts = []string{f.lacks}
	}
	return check
}

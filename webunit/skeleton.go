package webunit

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// A new service starts from a skeleton: the smallest program of its kind that
// listens where the platform tells it to, answers its health check and serves
// a page.

func skeleton(profile, version, slot string) (Manifest, map[string]string, bool) {
	m := Manifest{Schema: manifestSchema, Name: slot, Profile: profile, Version: version, Health: "/health"}
	switch profile {
	case profilePython:
		m.Start = []string{"python3", "app.py"}
		return m, map[string]string{"app.py": skeletonPython}, true
	case profileNode:
		m.Start = []string{"node", "server.js"}
		return m, map[string]string{
			"server.js":    skeletonNode,
			"package.json": "{\n  \"name\": \"" + slot + "\",\n  \"version\": \"1.0.0\",\n  \"private\": true,\n  \"scripts\": { \"start\": \"node server.js\" }\n}\n",
		}, true
	case profileGo:
		m.Build = []webservice.BuildStep{{Toolchain: "go", Argv: []string{"go", "build", "-trimpath", "-o", "app", "."}}}
		m.Test = []webservice.BuildStep{{Toolchain: "go", Argv: []string{"go", "test", "-json", "./..."}}}
		m.Artifact = &webservice.ArtifactSpec{Include: []string{"app"}, Entry: "app"}
		m.Start = []string{"{{ARTIFACT}}"}
		return m, map[string]string{
			"main.go":    skeletonGo,
			"go.mod":     "module " + slot + "\n\ngo " + version + "\n",
			".gitignore": "/app\n/data/\n",
		}, true
	case profileJava:
		m.Build = []webservice.BuildStep{{Toolchain: "java", Argv: []string{"mvn", "-B", "-DskipTests", "package"}}}
		m.Test = []webservice.BuildStep{{Toolchain: "java", Argv: []string{"mvn", "-B", "test"}, Report: "target/surefire-reports/*.xml"}}
		m.Artifact = &webservice.ArtifactSpec{Include: []string{"target/app.jar"}, Entry: "target/app.jar"}
		m.Start, m.StartTimeoutSeconds = []string{"java", "-jar", "{{ARTIFACT}}"}, 120
		return m, map[string]string{
			"pom.xml":                     strings.NewReplacer("@NAME@", slot, "@VERSION@", version).Replace(skeletonPom),
			"src/main/java/app/Main.java": skeletonJava,
			".gitignore":                  "/target/\n/data/\n",
		}, true
	}
	return Manifest{}, nil, false
}

// New is a service made from nothing.
type New struct {
	Agent   string
	Name    string
	Profile string
	Version string
	// Label is what its first version is called, empty for the first of the day.
	Label string
	By    string
}

// Create makes a service from a skeleton. The kind must be one this platform
// has.
func (s *Store) Create(ctx context.Context, owner string, order New, view webservice.CapabilityView, limit int) (Unit, error) {
	if owner == "" {
		return Unit{}, notFound()
	}
	name, err := cleanName(order.Name)
	if err != nil {
		return Unit{}, err
	}
	if order.Profile == "" {
		order.Profile = webservice.DefaultProfile
	}
	if _, usable := view.Profile(order.Profile, order.Version); !usable {
		return Unit{}, profileUnavailable(view, order.Profile, order.Version)
	}
	if order.Version == "" {
		order.Version = draftVersion(view, order.Profile, "")
	}
	u := newUnit(owner, order.Agent, name, OriginNew, order.By)
	m, texts, known := skeleton(order.Profile, order.Version, u.Slot)
	if !known {
		return Unit{}, failWith(CodeProfileUnavailable, "there is no skeleton for "+order.Profile+"; import a package instead", map[string]any{"available": view.Available()})
	}
	texts[ManifestFile] = string(m.render())
	texts[ReadmeFile] = string(m.readme(u.Slot))
	texts[EnvExampleFile] = string(m.envExample())
	files, err := s.objects.stage()
	if err != nil {
		return Unit{}, err
	}
	defer files.close()
	tree := Tree{}
	for path, text := range texts {
		c, err := files.add(ctx, strings.NewReader(text), small)
		if err != nil {
			return Unit{}, err
		}
		tree = append(tree, File{Path: path, Hash: c.Hash, Size: c.Size, Text: c.Text, Time: s.now().UTC().Truncate(time.Second)})
	}
	if problems := checked(m); len(problems) > 0 {
		return Unit{}, fail(CodeInvalidArgument, problems[0].Message)
	}
	return s.create(ctx, u, &newVersion{tree: tree.sort(), manifest: m, source: SourceNew, label: order.Label, by: order.By}, files, limit)
}

// profileUnavailable says which kinds there are, and why this one is not.
func profileUnavailable(view webservice.CapabilityView, profile, version string) error {
	details := map[string]any{"available": view.Available()}
	message := strings.TrimSpace(profile+" "+version) + " is not available on this platform"
	if versions := view.Versions(profile); len(versions) > 0 {
		details["versions"] = versions
		message += "; usable versions: " + strings.Join(versions, ", ")
	} else {
		for _, row := range view.Profiles {
			if row.Profile == profile && (version == "" || row.Version == version) && row.Reason != "" {
				details["reason"] = row.Reason
				message += ": " + row.Reason
				break
			}
		}
		message += "; available: " + strings.Join(view.Available(), ", ")
	}
	return failWith(CodeProfileUnavailable, message, details)
}

// usable is why a service of this kind cannot run on this platform now, or nil.
func usable(m Manifest, view webservice.CapabilityView) error {
	if !view.Negotiated {
		return fail("FEATURE_UNAVAILABLE", "a standing service needs a runner and a gateway that both support Web services; this platform's have not both been upgraded")
	}
	if _, usable := view.Profile(m.Profile, m.Version); !usable {
		return profileUnavailable(view, m.Profile, m.Version)
	}
	return nil
}

// runnable is why a manifest cannot be started on this platform now, or nil.
// What was made of it already may be started all the same (Host.startable).
func runnable(m Manifest, view webservice.CapabilityView) error {
	if err := usable(m, view); err != nil {
		return err
	}
	if len(m.Build) > 0 {
		const instead = ", so this service can be stored, changed and exported but not started"
		row, _ := view.Profile(m.Profile, m.Version)
		switch {
		case !view.Has(webservice.FeatureBuild) || !view.Has(webservice.FeatureArtifactLaunch):
			return fail("BUILD_UNAVAILABLE", "build steps are not available on this platform yet"+instead)
		case !row.Build:
			why := ""
			if row.Reason != "" {
				why = " (" + row.Reason + ")"
			}
			return fail("BUILD_UNAVAILABLE", strings.TrimSpace(m.Profile+" "+m.Version)+" has no build environment on this platform"+why+instead)
		}
	}
	return stepsRun(m, m.Build, view)
}

// stepsRun is why a step of a manifest would not be run on this platform, or
// nil: each toolchain runs so many commands. It is what the runner would answer
// once it was sent the source, said before. What the platform does not say is
// not held against a step.
func stepsRun(m Manifest, steps []webservice.BuildStep, view webservice.CapabilityView) error {
	if !view.Has(webservice.FeatureBuild) {
		return nil
	}
	for i, step := range steps {
		details := map[string]any{"step": i + 1, "toolchain": step.Toolchain}
		commands, known := toolchainCommands(m, step.Toolchain, view)
		if !known {
			names := toolchains(view)
			details["available"] = names
			return failWith(CodeProfileUnavailable, fmt.Sprintf("step %d: the %s toolchain is not one of this platform's: %s", i+1, step.Toolchain, strings.Join(names, ", ")), details)
		}
		if len(commands) > 0 && !slices.Contains(commands, step.Argv[0]) {
			// The panel reads this sentence where there are no details.
			details["command"], details["allowed"] = step.Argv[0], commands
			return failWith(CodeProfileUnavailable, fmt.Sprintf("step %d: the %s toolchain runs one of: %s", i+1, step.Toolchain, strings.Join(commands, ", ")), details)
		}
	}
	return nil
}

// toolchainCommands is what a toolchain runs for a manifest: that of its own
// kind is in the version it names, that of another language in the first that
// can build.
func toolchainCommands(m Manifest, toolchain string, view webservice.CapabilityView) (commands []string, known bool) {
	profile := toolchain + "-web"
	for _, row := range view.Profiles {
		if row.Build && row.Profile == profile && (m.Profile != profile || m.Version == "" || m.Version == row.Version) {
			return row.BuildCommands, true
		}
	}
	return nil, false
}

// toolchains names the toolchains of a platform.
func toolchains(view webservice.CapabilityView) []string {
	names := []string{}
	for _, row := range view.Profiles {
		if name := strings.TrimSuffix(row.Profile, "-web"); row.Build && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// put stores a small text as a file of a tree that is being made.
func (s *staged) put(ctx context.Context, path string, data []byte, at time.Time) (File, error) {
	c, err := s.add(ctx, bytes.NewReader(data), int64(len(data)))
	return File{Path: path, Hash: c.Hash, Size: c.Size, Text: c.Text, Time: at.UTC().Truncate(time.Second)}, err
}

const skeletonPython = `import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PAGE = """<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>新的服务</title>
<h1>新的服务</h1>
<p>改 <code>app.py</code> 就能换掉这一页。</p>
</html>
"""


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path == "/health":
            self.reply(200, "application/json", json.dumps({"status": "ok"}))
        elif path == "/":
            self.reply(200, "text/html; charset=utf-8", PAGE)
        else:
            self.reply(404, "text/plain; charset=utf-8", "not found")

    def reply(self, status, kind, text):
        body = text.encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    address = (os.environ.get("HOST", "127.0.0.1"), int(os.environ.get("PORT", "8080")))
    print("listening on %s:%d" % address, flush=True)
    ThreadingHTTPServer(address, Handler).serve_forever()
`

const skeletonNode = `'use strict';

const http = require('node:http');

const PAGE = ` + "`" + `<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>新的服务</title>
<h1>新的服务</h1>
<p>改 <code>server.js</code> 就能换掉这一页。</p>
</html>
` + "`" + `;

const server = http.createServer((request, response) => {
  const path = request.url.split('?', 1)[0];
  if (path === '/health') {
    response.writeHead(200, { 'Content-Type': 'application/json' });
    response.end(JSON.stringify({ status: 'ok' }));
  } else if (path === '/') {
    response.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    response.end(PAGE);
  } else {
    response.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
    response.end('not found');
  }
});

const host = process.env.HOST || '127.0.0.1';
const port = Number(process.env.PORT || 8080);
server.listen(port, host, () => console.log('listening on ' + host + ':' + port));
`

const skeletonGo = `package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
)

const page = ` + "`" + `<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>新的服务</title>
<h1>新的服务</h1>
<p>改 <code>main.go</code> 就能换掉这一页。</p>
</html>
` + "`" + `

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, ` + "`" + `{"status":"ok"}` + "`" + `)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page)
	})
	address := setting("HOST", "127.0.0.1") + ":" + setting("PORT", "8080")
	log.Print("listening on ", address)
	log.Fatal(http.ListenAndServe(address, mux))
}

func setting(name, otherwise string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return otherwise
}
`

const skeletonPom = `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"
         xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 http://maven.apache.org/xsd/maven-4.0.0.xsd">
  <modelVersion>4.0.0</modelVersion>
  <groupId>app</groupId>
  <artifactId>@NAME@</artifactId>
  <version>1.0.0</version>
  <packaging>jar</packaging>
  <properties>
    <maven.compiler.release>@VERSION@</maven.compiler.release>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>
  <build>
    <finalName>app</finalName>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-jar-plugin</artifactId>
        <version>3.5.0</version>
        <configuration>
          <archive>
            <manifest>
              <mainClass>app.Main</mainClass>
            </manifest>
          </archive>
        </configuration>
      </plugin>
    </plugins>
  </build>
</project>
`

const skeletonJava = `package app;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.Executors;

public final class Main {
    private static final String PAGE = """
            <!doctype html>
            <html lang="zh-CN">
            <meta charset="utf-8">
            <meta name="viewport" content="width=device-width, initial-scale=1">
            <title>新的服务</title>
            <h1>新的服务</h1>
            <p>改 <code>Main.java</code> 就能换掉这一页。</p>
            </html>
            """;

    private Main() {
    }

    public static void main(String[] args) throws IOException {
        String host = setting("HOST", "127.0.0.1");
        int port = Integer.parseInt(setting("PORT", "8080"));
        HttpServer server = HttpServer.create(new InetSocketAddress(host, port), 0);
        server.setExecutor(Executors.newFixedThreadPool(8));
        server.createContext("/", exchange -> {
            String path = exchange.getRequestURI().getPath();
            if (path.equals("/health")) {
                reply(exchange, 200, "application/json", "{\"status\":\"ok\"}");
            } else if (path.equals("/")) {
                reply(exchange, 200, "text/html; charset=utf-8", PAGE);
            } else {
                reply(exchange, 404, "text/plain; charset=utf-8", "not found");
            }
        });
        server.start();
        System.out.println("listening on " + host + ":" + port);
    }

    private static void reply(HttpExchange exchange, int status, String kind, String text) throws IOException {
        byte[] body = text.getBytes(StandardCharsets.UTF_8);
        exchange.getResponseHeaders().set("Content-Type", kind);
        exchange.sendResponseHeaders(status, body.length);
        try (OutputStream out = exchange.getResponseBody()) {
            out.write(body);
        }
    }

    private static String setting(String name, String otherwise) {
        String value = System.getenv(name);
        return value == null || value.isEmpty() ? otherwise : value;
    }
}
`

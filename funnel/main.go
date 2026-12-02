// mcp-funnel puts one local MCP login gate on the internet through
// Tailscale Funnel, without the Tailscale app: TLS ends on the phone.
//
//	mcp-funnel --hostname phone-mcp --target 127.0.0.1:8085 --state ~/.local/state/phone-mcp-funnel
//
// The first start needs TS_AUTHKEY (a Tailscale auth key). After that the
// login is saved in the state folder.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"tailscale.com/tsnet"
)

var version = "dev"

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func main() {
	hostname := flag.String("hostname", "", "name in your tailnet, e.g. phone-mcp")
	target := flag.String("target", "", "local login gate, e.g. 127.0.0.1:8085")
	state := flag.String("state", "", "folder for the Tailscale login")
	showVersion := flag.Bool("version", false, "show the version")
	flag.Parse()

	if *showVersion {
		fmt.Println("mcp-funnel", version)

		return
	}

	if !hostRe.MatchString(*hostname) {
		log.Fatal("--hostname: lowercase letters, digits and dashes")
	}

	host, _, err := net.SplitHostPort(*target)
	if err != nil || (host != "127.0.0.1" && host != "localhost") {
		log.Fatal("--target must be a local address like 127.0.0.1:8085")
	}

	if *state == "" {
		log.Fatal("--state is missing")
	}

	s := &tsnet.Server{
		Hostname: *hostname,
		Dir:      *state,
		AuthKey:  os.Getenv("TS_AUTHKEY"), // only needed on the first start
		Logf:     func(string, ...any) {},
	}
	defer s.Close()

	ln, err := s.ListenFunnel("tcp", ":443", tsnet.FunnelOnly())
	if err != nil {
		log.Fatal(err)
	}

	to, _ := url.Parse("http://" + *target)
	rp := httputil.NewSingleHostReverseProxy(to)
	rp.FlushInterval = -1 // pass MCP streaming answers through at once

	if d := s.CertDomains(); len(d) > 0 {
		log.Printf("funnel up on https://%s", d[0])

		// the installer reads this to tell you the real address (Tailscale
		// adds -1, -2 ... if the name is taken)
		os.WriteFile(strings.TrimRight(*state, "/")+"/address", []byte("https://"+d[0]+"\n"), 0o600)

		if strings.Split(d[0], ".")[0] != *hostname {
			log.Printf("note: the name %q is taken in your tailnet, Tailscale used %q", *hostname, strings.Split(d[0], ".")[0])
		}
	}

	srv := &http.Server{Handler: rp, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	log.Fatal(srv.Serve(ln))
}

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/abuxton/pheromone/internal/pki"
)

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// runCerts handles the 'certs' subcommand (currently: init).
func runCerts(args []string) int {
	if len(args) == 0 || args[0] != "init" {
		fmt.Fprintln(os.Stderr, "certs requires a subcommand: init")
		return 1
	}
	fs := flag.NewFlagSet("certs init", flag.ContinueOnError)
	dir := fs.String("dir", "certs", "output directory")
	serverNames := fs.String("server-name", "localhost,127.0.0.1", "comma-separated DNS names or IPs for the server certificate")
	var agents stringList
	fs.Var(&agents, "agent", "agent identity to issue a certificate for (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	var names []string
	for _, n := range strings.Split(*serverNames, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	res, err := pki.InitDev(pki.DevOptions{Dir: *dir, ServerNames: names, Agents: agents})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	fmt.Println("Development certificates — for local and test use only; use your own CA in production.")
	for _, f := range res.Created {
		fmt.Println("  created", f)
	}
	for _, f := range res.Kept {
		fmt.Println("  kept   ", f)
	}
	fmt.Printf(`
Server config (mutual TLS):
  server:
    tls_cert_file: %[1]s/%[2]s
    tls_key_file: %[1]s/%[3]s
    tls_client_ca_file: %[1]s/%[4]s
Agent config:
  agent:
    tls_ca_cert_file: %[1]s/%[4]s
    tls_cert_file: %[1]s/%[5]s/<agent>.pem
    tls_key_file: %[1]s/%[5]s/<agent>-key.pem
`, *dir, pki.ServerCertFile, pki.ServerKeyFile, pki.CACertFile, pki.AgentsDir)
	return 0
}

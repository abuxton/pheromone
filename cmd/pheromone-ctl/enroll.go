package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"
)

// Rows for /api/v1/enrollment (FEAT-8).
type enrollTokenRow struct {
	ID        string     `json:"id" yaml:"id"`
	AgentName string     `json:"agent_name" yaml:"agent_name"`
	CreatedBy string     `json:"created_by,omitempty" yaml:"created_by,omitempty"`
	CreatedAt time.Time  `json:"created_at" yaml:"created_at"`
	ExpiresAt time.Time  `json:"expires_at" yaml:"expires_at"`
	State     string     `json:"state" yaml:"state"`
	UsedAt    *time.Time `json:"used_at,omitempty" yaml:"used_at,omitempty"`
	JoinToken string     `json:"join_token,omitempty" yaml:"join_token,omitempty"`
}

type enrollRecordRow struct {
	AgentName   string    `json:"agent_name" yaml:"agent_name"`
	Fingerprint string    `json:"fingerprint" yaml:"fingerprint"`
	EnrolledAt  time.Time `json:"enrolled_at" yaml:"enrolled_at"`
	ExpiresAt   time.Time `json:"expires_at" yaml:"expires_at"`
	RemoteAddr  string    `json:"remote_addr,omitempty" yaml:"remote_addr,omitempty"`
}

type enrollDenialRow struct {
	At         time.Time `json:"at" yaml:"at"`
	AgentName  string    `json:"agent_name,omitempty" yaml:"agent_name,omitempty"`
	Reason     string    `json:"reason" yaml:"reason"`
	RemoteAddr string    `json:"remote_addr,omitempty" yaml:"remote_addr,omitempty"`
}

type enrollRecordsRow struct {
	Enrolled []enrollRecordRow `json:"enrolled" yaml:"enrolled"`
	Denied   []enrollDenialRow `json:"denied" yaml:"denied"`
}

// runEnroll handles 'enroll' (admin only): join tokens and enrolment records.
func runEnroll(c *client, args []string, output string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "enroll requires a subcommand: token, list")
		return 1
	}
	switch args[0] {
	case "token":
		return runEnrollToken(c, args[1:], output)
	case "list":
		var recs enrollRecordsRow
		if err := c.get("/api/v1/enrollment/agents", &recs); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		printOutput(recs, output, func(interface{}) { printEnrollRecords(recs) })
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown enroll subcommand %q\n", args[0])
		return 1
	}
}

func runEnrollToken(c *client, args []string, output string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "enroll token requires a subcommand: create, list, revoke")
		return 1
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("enroll token create", flag.ContinueOnError)
		agent := fs.String("agent", "", "agent name the token enrols (required)")
		ttl := fs.String("ttl", "", "token lifetime, e.g. 1h (default: server setting)")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 1
		}
		if *agent == "" {
			fmt.Fprintln(os.Stderr, "usage: pheromone-ctl enroll token create --agent <name> [--ttl 1h]")
			return 1
		}
		var tok enrollTokenRow
		if err := c.post("/api/v1/enrollment/tokens", map[string]string{"agent_name": *agent, "ttl": *ttl}, &tok); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		printOutput(tok, output, func(interface{}) {
			fmt.Printf("Join token for %s (id %s, expires %s). It is shown only once:\n\n%s\n\n",
				tok.AgentName, tok.ID, tok.ExpiresAt.Format(time.RFC3339), tok.JoinToken)
			fmt.Println("Start the agent with --enroll-token <token>, PHEROMONE_ENROLL_TOKEN or agent.enrollment_token.")
		})
		return 0
	case "list":
		var toks []enrollTokenRow
		if err := c.get("/api/v1/enrollment/tokens", &toks); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		printOutput(toks, output, func(interface{}) {
			tbl := newTable("ID\tAGENT\tSTATE\tCREATED BY\tEXPIRES")
			for _, t := range toks {
				tbl.row("%s\t%s\t%s\t%s\t%s\n", t.ID, t.AgentName, t.State, t.CreatedBy, t.ExpiresAt.Format(time.RFC3339))
			}
			tbl.flush()
		})
		return 0
	case "revoke":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: pheromone-ctl enroll token revoke <id>")
			return 1
		}
		if err := c.delete("/api/v1/enrollment/tokens/" + args[1]); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Printf("revoked token %s\n", args[1])
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown enroll token subcommand %q\n", args[0])
		return 1
	}
}

func printEnrollRecords(r enrollRecordsRow) {
	tbl := newTable("AGENT\tENROLLED\tEXPIRES\tFINGERPRINT\tFROM")
	for _, e := range r.Enrolled {
		fp := e.Fingerprint
		if len(fp) > 16 {
			fp = fp[:16] + "…"
		}
		tbl.row("%s\t%s\t%s\t%s\t%s\n", e.AgentName, fmtTime(e.EnrolledAt), e.ExpiresAt.Format("2006-01-02"), fp, e.RemoteAddr)
	}
	tbl.flush()
	if len(r.Denied) > 0 {
		fmt.Println("\nRefused enrolments (newest last):")
		for _, d := range r.Denied {
			fmt.Printf("  %s  %s  %s  %s\n", d.At.Format(time.RFC3339), d.AgentName, d.Reason, d.RemoteAddr)
		}
	}
}

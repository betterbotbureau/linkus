package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/betterbotbureau/linkus/internal/identity"
	"github.com/betterbotbureau/linkus/internal/node"
)

// The agent client: commands that read other Link Nodes the way a
// visitor's browser does, and the MCP server that gives an AI agent the
// same as tools.

func init() {
	addCommand("log", command{"lookup", "lookup <node>     who another Link Node is: online or not, and its card", cmdLookup})
	addCommand("lookup", command{"get", "get <node> [path] read a file from another Link Node (-o file saves it, --text for a page as text)", cmdGet})
	addCommand("get", command{"mcp", "mcp              tools for your AI agent (Model Context Protocol, over stdin/stdout)", cmdMCP})
}

// mcpMessages gives the MCP server this node's messaging, in builds that
// have it (nil leaves the message tools out).
var mcpMessages func(cfg node.Config, log *slog.Logger) node.MCPMessages

// leadingWords splits the command's words from its flags.
func leadingWords(args []string) (words, rest []string) {
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		words, args = append(words, args[0]), args[1:]
	}
	return words, args
}

func cmdLookup(args []string) error {
	words, args := leadingWords(args)
	if len(words) != 1 {
		return errors.New("usage: linknode lookup <node-id or address>")
	}
	cfg, err := parseConfig("lookup", args, nil)
	if err != nil {
		return err
	}
	id, _, err := node.ParseNodeRef(words[0])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	l, err := node.LookupNode(ctx, cfg.Server, id)
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return fmt.Errorf("there is no Link Node %s", id)
		}
		return err
	}
	fmt.Println(node.DescribeLookup(l))
	return nil
}

func cmdGet(args []string) error {
	words, args := leadingWords(args)
	if len(words) < 1 || len(words) > 2 {
		return errors.New("usage: linknode get <node-id or address> [path] [-o file] [--text]")
	}
	var out string
	var asText bool
	var max int64
	cfg, err := parseConfig("get", args, func(fs *flag.FlagSet) {
		fs.StringVar(&out, "o", "", "save to this file instead of printing")
		fs.BoolVar(&asText, "text", false, "print an HTML page as readable text, with its links")
		fs.Int64Var(&max, "max", node.DefaultPeerFetchMax, "the most bytes to read")
	})
	if err != nil {
		return err
	}
	id, path, err := node.ParseNodeRef(words[0])
	if err != nil {
		return err
	}
	if len(words) == 2 {
		path = words[1]
	}
	if path == "" {
		path = "/"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	f, err := node.FetchFromNode(ctx, cfg.Server, cfg.STUN, id, path, max)
	if err != nil {
		return err
	}
	if f.Truncated {
		fmt.Fprintf(os.Stderr, "linknode: the file is %d bytes; only the first %d were read (--max)\n", f.Size, len(f.Body))
	}
	body := f.Body
	if asText && strings.HasPrefix(strings.ToLower(f.ContentType), "text/html") {
		base, _ := url.Parse("https://" + id + ".node" + path)
		title, text, links := node.PageText(f.Body, base)
		var b strings.Builder
		if title != "" {
			b.WriteString("Title: " + title + "\n\n")
		}
		b.WriteString(text + "\n")
		if len(links) > 0 {
			b.WriteString("\nLinks:\n")
			for _, l := range links {
				b.WriteString("  " + l + "\n")
			}
		}
		body = []byte(b.String())
	}
	if out != "" {
		if err := os.WriteFile(out, body, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Saved %s (%s, %d bytes) from node %s.\n", out, f.ContentType, len(body), id)
		return nil
	}
	_, err = os.Stdout.Write(body)
	return err
}

const mcpHelp = `Usage: linknode mcp

Runs an MCP server on stdin/stdout, so your AI agent can look up other
Link Nodes and read their pages over the direct connection (with the
Link Node app, also message them). Your agent's app starts it. The
simplest way to set it up is to tell your agent:

  Connect yourself to Link Node: follow the "Connect yourself" section
  of https://link.us/agents.md

Or add it yourself, for example:

  Claude Code:  claude mcp add link-node -- linknode mcp
  Codex:        codex mcp add link-node -- linknode mcp
  Others:       command "linknode", arguments ["mcp"]

Add --data-dir if this node's settings aren't in the usual place.
What other nodes serve is shown to the agent as untrusted data.`

func cmdMCP(args []string) error {
	words, args := leadingWords(args)
	if len(words) > 0 {
		fmt.Println(mcpHelp)
		return nil
	}
	cfg, err := parseConfig("mcp", args, nil)
	if err != nil {
		return err
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	mc := node.MCPConfig{Server: cfg.Server, STUN: cfg.STUN, Version: version}
	if id, err := identity.Load(cfg.DataDir); err == nil {
		mc.Self = id.NodeID
	}
	if mcpMessages != nil {
		mc.Messages = mcpMessages(cfg, quiet)
	}
	if isRunning != nil {
		mc.Running = func() bool { return isRunning(cfg) }
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// stdout carries the protocol only: anything else goes to stderr.
	return node.ServeMCP(ctx, mc, os.Stdin, os.Stdout)
}

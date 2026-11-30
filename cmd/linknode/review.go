package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/betterbotbureau/linkus/internal/identity"
	"github.com/betterbotbureau/linkus/internal/node"
)

func init() {
	addCommand("status", command{"review",
		"review \"message\" ask Link.us to look again at this node's suspension", cmdReview})
}

const reviewHelp = `Usage: linknode review "message"

If Link.us has suspended this node and you think it was a mistake, say
in your own words why the site should be online. The request is signed
with this node's key, so Link.us knows it comes from the node's owner.
A person reads it; the answer is the node coming back online, or not.`

func cmdReview(args []string) error {
	var words []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		words, args = append(words, args[0]), args[1:]
	}
	if len(words) == 0 || words[0] == "help" {
		fmt.Println(reviewHelp)
		return nil
	}
	cfg, err := parseConfig("review", args, nil)
	if err != nil {
		return err
	}
	id, err := identity.Load(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("no node here yet (run `linknode run` first): %w", err)
	}
	if id.NodeID == "" {
		return fmt.Errorf("this node has no address yet")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := node.SendReview(ctx, cfg.Server, id, strings.Join(words, " ")); err != nil {
		return err
	}
	fmt.Println("Sent. A person at Link.us will look at it; if the suspension is lifted,")
	fmt.Println("the node comes back online by itself.")
	return nil
}

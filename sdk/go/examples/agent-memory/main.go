// Recipe: give an agent durable memory with the Cache Me Outside Go SDK.
//
//	CMO_URL=https://cache.example.com CMO_TOKEN=cmo_tok_... go run ./examples/agent-memory
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	cmo "github.com/GoDeskHQ/Cache-Me-Outside/sdk/go"
)

func main() {
	ctx := context.Background()
	c := cmo.NewClient(os.Getenv("CMO_URL"), os.Getenv("CMO_TOKEN"))
	_ = c.CreateBank(ctx, "demo-agent", 30) // already exists is fine
	if _, err := c.Remember(ctx, "demo-agent", cmo.RememberInput{Kind: "decision", Key: "db.engine", Content: "Use Postgres for the control plane"}); err != nil {
		log.Fatal(err)
	}
	cp, err := c.Checkpoint(ctx, "demo-agent", "after-db-decision")
	if err != nil {
		log.Fatal(err)
	}
	ms, err := c.Recall(ctx, "demo-agent", "postgres", cmo.RecallOptions{Limit: 5})
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range ms {
		fmt.Printf("%s %s: %s\n", m.ID, m.Kind, m.Content)
	}
	b, err := c.Brief(ctx, "demo-agent", "")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("decisions in brief:", len(b.Decisions), "checkpoint:", cp)
}

// Command ipcscan lists the IPC channels the Electron sources use and writes
// the inventory the coverage test in internal/ipc is pinned to.
//
//	go run ./cmd/ipcscan -root .. -out internal/ipc/testdata/channels.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/ipc/chanscan"
)

func main() {
	root := flag.String("root", "..", "repository root")
	out := flag.String("out", "", "write the inventory here (default stdout)")
	status := flag.Bool("status", false, "print the per-channel status table (markdown) instead of the inventory")
	flag.Parse()
	inv, err := chanscan.BuildInventory(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *status {
		printStatus(inv)
		return
	}
	b, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	b = append(b, '\n')
	if *out == "" {
		os.Stdout.Write(b)
		return
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func printStatus(inv chanscan.Inventory) {
	reg, err := ipc.NewRegistry(&ipc.Deps{})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	rows := ipc.StatusRows(reg, inv)
	counts := map[ipc.State]int{}
	for _, r := range rows {
		counts[r.State]++
	}
	fmt.Println("| Channel | State | Used by | Sites | Reason |")
	fmt.Println("|---|---|---|---|---|")
	for _, r := range rows {
		fmt.Printf("| `%s` | %s | %s | %d | %s |\n", r.Channel, r.State, r.Senders, r.Sites, r.Reason)
	}
	fmt.Printf("\n%d channels: %d implemented, %d answers, %d internal, %d deferred, %d orphan\n",
		len(rows), counts[ipc.Implemented], counts[ipc.Answer], counts[ipc.Internal], counts[ipc.Deferred], counts[ipc.Orphan])
}

package ipc

import "context"

// MachineID is the channel that replaces the renderer's use of the
// node-machine-id package. It has no Electron counterpart.
const MachineID = "machine:id"

func init() { RegisterGroup("machineid", machineIDGroup) }

// machineIDAPI is the part of machineid.Service the channel uses.
type machineIDAPI interface {
	ID(ctx context.Context) (string, error)
}

func machineIDGroup(d *Deps) []Entry { return machineIDEntries(d.MachineID) }

func machineIDEntries(svc machineIDAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: MachineID, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"machineid.Service.ID"},
			Note:    "answers a keyed hash of the machine ID, never the ID; an empty text when the machine has none, as getMachineID did",
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			id, err := svc.ID(ctx)
			if err != nil {
				// The renderer only uses the value in log names and a log
				// line; no ID is not worth failing the start-up for.
				return Result{Value: ""}, nil
			}
			return Result{Value: id}, nil
		}),
	}
}

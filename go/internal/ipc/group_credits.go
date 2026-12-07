package ipc

import (
	"context"

	"github.com/axonops/axonops-workbench/go/internal/services/credits"
)

// The About dialog's lists, which the renderer read from credits.db with
// better-sqlite3. The rows keep the field names of the database's columns.
//
//	credits:list     -> [{name, license, repository, content}]
//	credits:licenses -> [{code, name, content}]
//
// A failure answers an empty list: the dialog only shows less.
const (
	CreditsList     = "credits:list"
	CreditsLicenses = "credits:licenses"
)

type creditsAPI interface {
	Credits(ctx context.Context) ([]credits.Credit, error)
	Licenses(ctx context.Context) ([]credits.License, error)
}

func init() { RegisterGroup("credits", creditsGroup) }

func creditsGroup(d *Deps) []Entry {
	// A nil service pointer in an interface is not a nil interface.
	if d.Credits == nil {
		return creditsEntries(nil)
	}
	return creditsEntries(d.Credits)
}

func creditsEntries(svc creditsAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: CreditsList, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"credits.Service.Credits"},
			Note:    "the package notices, in the database's order; any failure answers an empty list",
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			out := []credits.Credit{}
			if svc != nil {
				if res, err := svc.Credits(ctx); err == nil && res != nil {
					out = res
				} else if cerr := ctx.Err(); cerr != nil {
					return Result{}, cerr
				}
			}
			return Result{Value: out}, nil
		}),
		Handle(Spec{
			Channel: CreditsLicenses, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"credits.Service.Licenses"},
			Note:    "the general license texts; any failure answers an empty list",
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			out := []credits.License{}
			if svc != nil {
				if res, err := svc.Licenses(ctx); err == nil && res != nil {
					out = res
				} else if cerr := ctx.Err(); cerr != nil {
					return Result{}, cerr
				}
			}
			return Result{Value: out}, nil
		}),
	}
}

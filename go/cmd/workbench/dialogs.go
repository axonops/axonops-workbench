package main

import (
	"context"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// wailsDialogs shows the native dialogs for the files service. The service
// validates the request and the answer; this only translates.
type wailsDialogs struct {
	app *application.App
}

func (d wailsDialogs) Choose(_ context.Context, req files.DialogRequest) ([]string, error) {
	switch req.Kind {
	case files.DialogOpenFile, files.DialogFolder:
		dlg := d.app.Dialog.OpenFile().
			CanChooseFiles(req.Kind == files.DialogOpenFile).
			CanChooseDirectories(req.Kind == files.DialogFolder).
			CanCreateDirectories(req.Kind == files.DialogFolder).
			SetTitle(req.Title)
		for _, f := range req.Filters {
			dlg.AddFilter(f.Name, pattern(f.Extensions))
		}
		if req.Multiple {
			return dlg.PromptForMultipleSelection()
		}
		p, err := dlg.PromptForSingleSelection()
		return single(p, err)
	case files.DialogSaveFile:
		// Wails v3.1.0 does not enable overwrite confirmation on the GTK3 save
		// dialog, and Windows and macOS rely on the platform default. The files
		// service therefore only replaces a file that existed at pick time.
		dlg := d.app.Dialog.SaveFile().SetMessage(req.Title).CanCreateDirectories(true)
		if req.DefaultName != "" {
			dlg.SetFilename(req.DefaultName)
		}
		for _, f := range req.Filters {
			dlg.AddFilter(f.Name, pattern(f.Extensions))
		}
		p, err := dlg.PromptForSingleSelection()
		return single(p, err)
	}
	return nil, files.ErrDialog
}

// single maps the empty path of a cancelled dialog to no selection.
func single(p string, err error) ([]string, error) {
	if err != nil || p == "" {
		return nil, err
	}
	return []string{p}, nil
}

// pattern turns ["pem", "key"] into "*.pem;*.key".
func pattern(exts []string) string {
	parts := make([]string, len(exts))
	for i, e := range exts {
		parts[i] = "*." + e
	}
	return strings.Join(parts, ";")
}

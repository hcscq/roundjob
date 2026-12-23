package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	customauth "example.com/custom-distro/auth"
	customplugin "example.com/custom-distro/plugin"
	customweb "example.com/custom-distro/web"

	"github.com/roundjob/roundjob/pkg/app"
	_ "github.com/roundjob/roundjob/pkg/auth/local"
	_ "github.com/roundjob/roundjob/pkg/auth/oidc"
	_ "github.com/roundjob/roundjob/plugins/k8s"
	_ "github.com/roundjob/roundjob/plugins/wsagent"
	_ "github.com/roundjob/roundjob/plugins/xxl"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(app.RunHealthcheckCLI())
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.New(
		ctx,
		app.WithPlugin(customplugin.New()),
		app.WithAuthProvider(customauth.New()),
		app.WithWebFS(customweb.FS),
	)
	if err != nil {
		slog.Error("custom distro startup failed", "err", err)
		os.Exit(1)
	}
	if err := a.Run(ctx); err != nil {
		slog.Error("custom distro runtime error", "err", err)
		os.Exit(1)
	}
}

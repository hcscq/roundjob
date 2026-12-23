// Command scheduler is the RoundJob control plane.
// Every replica serves the console API, registered plugin protocols, the
// scheduler tick, and the Kubernetes CronJob management plane.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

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

	a, err := app.New(ctx)
	if err != nil {
		slog.Error("startup failed", "err", err)
		os.Exit(1)
	}
	if err := a.Run(ctx); err != nil {
		slog.Error("runtime error", "err", err)
		os.Exit(1)
	}
}

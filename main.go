// routeros-schema downloads and reads the RouterOS command schema out of the firmware packages.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/bakedChicken/routeros-schema/cmd"
	"github.com/spf13/cobra"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	root := &cobra.Command{
		Use:           "routeros-schema",
		Short:         "Read the RouterOS command schema from firmware packages",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddCommand(cmd.NewFetchCommand(), cmd.NewExtractCommand())
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "routeros-schema:", err)
		os.Exit(1)
	}
}

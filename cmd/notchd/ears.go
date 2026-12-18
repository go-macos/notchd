package main

import (
	"fmt"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/notchd/client"
)

// earsState is the word printed for the state of the ears.
func earsState(folded bool) string {
	if folded {
		return "folded"
	}
	return "unfolded"
}

// earsCmd folds, unfolds or toggles the ears of a running daemon, and prints
// the resulting state.
func earsCmd() *cobra.Command {
	var socket string
	ears := &cobra.Command{Use: "ears", Short: "Fold or unfold the ears of a running daemon"}
	ears.PersistentFlags().StringVar(&socket, "socket", "", "socket path (default: under the user config directory)")
	for _, v := range []struct {
		use, short string
		action     client.EarsAction
	}{
		{"fold", "Fold the ears so the menu bar below them shows", client.EarsFold},
		{"unfold", "Unfold the ears", client.EarsUnfold},
		{"toggle", "Fold the ears if shown, unfold them if folded", client.EarsToggle},
		{"status", "Print whether the ears are folded", client.EarsState},
	} {
		ears.AddCommand(&cobra.Command{
			Use:   v.use,
			Short: v.short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				c, err := client.Dial(socket)
				if err != nil {
					return err
				}
				folded, err := c.Ears(cmd.Context(), v.action)
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), earsState(folded))
				return nil
			},
		})
	}
	return ears
}

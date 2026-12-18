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

// shortcutLine says what the hot key was GRANTED, and when that is not what was
// asked for, what was asked for: the ladder moved it, or nothing was left.
func shortcutLine(i client.EarsInfo) string {
	switch {
	case i.Shortcut != "" && i.Wanted != "":
		return fmt.Sprintf("shortcut: %s (asked for %s, it was taken)", i.Shortcut, i.Wanted)
	case i.Shortcut != "":
		return "shortcut: " + i.Shortcut
	case i.Wanted != "":
		return fmt.Sprintf("shortcut: none (asked for %s, it could not be claimed)", i.Wanted)
	}
	return "shortcut: none"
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
		{"status", "Print whether the ears are folded, and the shortcut that was granted", client.EarsState},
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
				info, err := c.EarsInfo(cmd.Context(), v.action)
				if err != nil {
					return err
				}
				w := cmd.OutOrStdout()
				fmt.Fprintln(w, earsState(info.Folded))
				if v.action == client.EarsState {
					fmt.Fprintln(w, shortcutLine(info))
				}
				return nil
			},
		})
	}
	return ears
}

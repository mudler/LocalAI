// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"flag"
	"fmt"
	"net/mail"
	"os"
	"strings"

	"github.com/mudler/LocalAI/addons/gmail/internal/team"
)

func teamCommand(args []string) int {
	flags := flag.NewFlagSet("team", flag.ContinueOnError)
	dir := flags.String("data-dir", "", "absolute add-on data directory")
	account := flags.String("account", "", "Google account email")
	principal := flags.String("principal", "", "LocalAI user ID")
	kind := flags.String("kind", "", "task or event")
	item := flags.String("item", "", "Google item ID")
	principals := flags.String("principals", "", "comma-separated LocalAI user IDs")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "expected action: add, remove, list, assignments, show, or assign")
		return 2
	}
	email := strings.ToLower(strings.TrimSpace(*account))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" {
		fmt.Fprintln(os.Stderr, "account must be a Google account email")
		return 2
	}
	store, err := team.Open(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer store.Close()
	ctx := context.Background()
	switch flags.Arg(0) {
	case "add":
		err = store.AddMember(ctx, email, *principal)
	case "remove":
		err = store.RemoveMember(ctx, email, *principal)
	case "list":
		var members []string
		members, err = store.Members(ctx, email)
		if err == nil {
			for _, member := range members {
				fmt.Println(member)
			}
		}
	case "assignments":
		var items []team.Item
		items, err = store.MemberItems(ctx, email, *principal)
		if err == nil {
			for _, entry := range items {
				fmt.Printf("%s\t%s\n", entry.Kind, entry.ID)
			}
		}
	case "show":
		var members []string
		members, err = store.Assignments(ctx, email, *kind, *item)
		if err == nil {
			for _, member := range members {
				fmt.Println(member)
			}
		}
	case "assign":
		specified := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "principals" {
				specified = true
			}
		})
		if !specified {
			fmt.Fprintln(os.Stderr, "assign requires -principals (use an empty value to clear)")
			return 2
		}
		var ids []string
		if *principals != "" {
			for _, id := range strings.Split(*principals, ",") {
				ids = append(ids, strings.TrimSpace(id))
			}
		}
		err = store.SetAssignments(ctx, email, *kind, *item, ids)
	default:
		fmt.Fprintln(os.Stderr, "expected action: add, remove, list, assignments, show, or assign")
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ismailshak/sprig/internal/auth"
	sprighttp "github.com/ismailshak/sprig/internal/http"
	"github.com/ismailshak/sprig/internal/store"
)

// admin runs sprig admin invite and sprig admin setup. There is no HTTP route
// for either, because anyone who can run the binary already controls the
// server.
func admin(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	unknown := fmt.Errorf("unknown admin command %q: the commands are invite and setup", strings.Join(args, " "))
	var command string
	var rest []string
	if len(args) > 0 {
		command, rest = args[0], args[1:]
	}
	switch command {
	case "invite":
		flags := flag.NewFlagSet("sprig admin invite", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		handle := flags.String("user", "", "the handle of the account the sign-in link is for")
		if err := flags.Parse(rest); err != nil {
			return fmt.Errorf("sprig admin invite: %w", err)
		}
		if *handle == "" || flags.NArg() > 0 {
			return errors.New("sprig admin invite takes --user <handle> and nothing else")
		}
		return adminInvite(ctx, getenv, stdout, *handle)
	case "setup":
		if len(args) > 1 {
			return errors.New("sprig admin setup takes no arguments")
		}
		return adminSetup(ctx, getenv, stdout)
	default:
		return unknown
	}
}

// adminInvite issues a sign-in link for the account with handle and
// prints it with the date it expires.
func adminInvite(ctx context.Context, getenv func(string) string, stdout io.Writer, handle string) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	pool, err := store.Open(ctx, cfg.databaseURL, nil)
	if err != nil {
		return err
	}
	defer pool.Close()

	made, err := auth.IssueSignInLink(ctx, store.New(pool), time.Now(), handle)
	switch {
	case errors.Is(err, auth.ErrUnknownHandle):
		return fmt.Errorf("no open account has the handle %q", handle)
	case errors.Is(err, auth.ErrNoLiveMembership):
		return fmt.Errorf("%s is not a member of any garden, so invite them from a garden's People page instead", handle)
	case err != nil:
		return err
	}
	expires := made.Invite.ExpiresAt.In(locationOf(made.User.Timezone)).Format("2 January 2006")
	_, err = fmt.Fprintf(stdout, "%s\nThe sign-in link adds a passkey to %s's account. It works once, until %s.\n",
		cfg.baseURL.String()+sprighttp.InvitedPath(made.Token), made.User.DisplayName, expires)
	return err
}

// adminSetup issues a setup link and prints it with the date it expires. The
// date is in the server's local zone, because the link belongs to no account
// whose zone could be used.
func adminSetup(ctx context.Context, getenv func(string) string, stdout io.Writer) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	pool, err := store.Open(ctx, cfg.databaseURL, nil)
	if err != nil {
		return err
	}
	defer pool.Close()

	made, err := auth.IssueSetupLink(ctx, store.New(pool), time.Now())
	if err != nil {
		return err
	}
	expires := made.Link.ExpiresAt.In(time.Local).Format("2 January 2006")
	_, err = fmt.Fprintf(stdout, "%s\nThe setup link sets up one garden. It works once, until %s.\n",
		cfg.baseURL.String()+sprighttp.SetupLinkPath(made.Token), expires)
	return err
}

// locationOf returns the time zone named zone, or UTC when no zone has that
// name, so a printed date is never missing.
func locationOf(zone string) *time.Location {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.UTC
	}
	return loc
}

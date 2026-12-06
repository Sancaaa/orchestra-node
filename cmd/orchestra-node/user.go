package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"orchestra-node/internal/store"
)

const userUsage = `usage:
  orchestra-node user create [--admin | -role viewer|operator|admin] [-data DIR] <name>
  orchestra-node user passwd [-data DIR] <name>
  orchestra-node user totp-reset [-data DIR] <name>
  orchestra-node user disable [-data DIR] <name>
  orchestra-node user enable [-data DIR] <name>
  orchestra-node user list [-data DIR]`

func userCommand(args []string, defaultDir string) error {
	if len(args) == 0 {
		return errors.New(userUsage)
	}
	action := args[0]
	flags := flag.NewFlagSet("user "+action, flag.ContinueOnError)
	dataDir := flags.String("data", defaultDir, "folder where orchestra-node.db is stored")
	adminFlag := flags.Bool("admin", false, "create an admin user")
	roleFlag := flags.String("role", "", "role for create: viewer, operator or admin")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}

	switch action {
	case "create", "passwd", "totp-reset", "disable", "enable":
		if flags.NArg() != 1 {
			return fmt.Errorf("give one user name after the flags:\n  orchestra-node user %s [-data DIR] <name>", action)
		}
	case "list":
		if flags.NArg() != 0 {
			return errors.New("usage: orchestra-node user list [-data DIR]")
		}
	default:
		return fmt.Errorf("unknown user command %q\n%s", action, userUsage)
	}

	warning, err := store.PrepareDir(*dataDir)
	if err != nil {
		return err
	}
	if warning != "" {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	db, err := store.OpenDB(filepath.Join(*dataDir, store.DBFile))
	if err != nil {
		return err
	}
	defer db.Close()

	if n, err := store.ImportLegacyAuthJSON(db, *dataDir); err != nil {
		return err
	} else if n > 0 {
		fmt.Fprintf(os.Stderr, "Imported %d user(s) from legacy auth.json as admin.\n", n)
	}

	switch action {
	case "create":
		role := *roleFlag
		if *adminFlag || role == "" {
			role = store.RoleAdmin
		}
		if !store.ValidRole(role) {
			return store.ErrInvalidRole
		}
		password, err := askNewPassword()
		if err != nil {
			return err
		}
		u, err := store.CreateUser(db, flags.Arg(0), password, role)
		if err != nil {
			return err
		}
		fmt.Printf("Created %s %q.\n", u.Role, u.Username)
		return nil

	case "passwd":
		u, _, err := store.FindForLogin(db, flags.Arg(0))
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no user named %q", store.NormalizeUsername(flags.Arg(0)))
		}
		if err != nil {
			return err
		}
		password, err := askNewPassword()
		if err != nil {
			return err
		}
		if err := store.SetPassword(db, u.ID, password); err != nil {
			return err
		}
		if err := store.DeleteUserSessions(db, u.ID); err != nil {
			return err
		}
		fmt.Printf("Updated password for %q and signed out their sessions.\n", u.Username)
		return nil

	case "totp-reset":
		u, _, err := store.FindForLogin(db, flags.Arg(0))
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no user named %q", store.NormalizeUsername(flags.Arg(0)))
		}
		if err != nil {
			return err
		}
		if err := store.ResetTOTP(db, u.ID); err != nil {
			return err
		}
		fmt.Printf("Reset authenticator for %q and signed out their sessions.\n", u.Username)
		return nil

	case "disable":
		u, _, err := store.FindForLogin(db, flags.Arg(0))
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no user named %q", store.NormalizeUsername(flags.Arg(0)))
		}
		if err != nil {
			return err
		}
		if err := store.SetDisabled(db, u.ID, true); err != nil {
			return err
		}
		fmt.Printf("Disabled user %q and signed out their sessions.\n", u.Username)
		return nil

	case "enable":
		u, _, err := store.FindForLogin(db, flags.Arg(0))
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no user named %q", store.NormalizeUsername(flags.Arg(0)))
		}
		if err != nil {
			return err
		}
		if err := store.SetDisabled(db, u.ID, false); err != nil {
			return err
		}
		fmt.Printf("Enabled user %q.\n", u.Username)
		return nil

	case "list":
		users, err := store.ListUsers(db)
		if err != nil {
			return err
		}
		if len(users) == 0 {
			fmt.Println("No users yet. Run: orchestra-node user create --admin <name>")
			return nil
		}
		fmt.Printf("%-24s %-10s %-10s %-10s %s\n", "USER", "ROLE", "STATUS", "TOTP", "CREATED")
		for _, u := range users {
			status := "active"
			if u.Disabled {
				status = "disabled"
			}
			totp := "pending"
			if u.TOTPEnabled {
				totp = "enabled"
			}
			fmt.Printf("%-24s %-10s %-10s %-10s %s\n", u.Username, u.Role, status, totp, time.Unix(u.CreatedAt, 0).Format("2006-01-02"))
		}
		return nil
	}
	return nil
}

// askNewPassword asks twice on a terminal so a typo is not locked in. When
// stdin is a pipe it reads one line.
func askNewPassword() (string, error) {
	password, interactive, err := readPassword(fmt.Sprintf("Password (%d to %d characters): ", store.MinPasswordLen, store.MaxPasswordLen))
	if err != nil {
		return "", err
	}
	if interactive {
		again, _, err := readPassword("Again: ")
		if err != nil {
			return "", err
		}
		if again != password {
			return "", errors.New("the two passwords are not the same")
		}
	}
	return password, nil
}

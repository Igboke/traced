package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	postgresadapter "traced/internal/adapters/postgres"
	"traced/internal/adapters/system"
	"traced/internal/app"
	"traced/internal/domain"
)

func runCLI(args []string) error {
	switch args[0] {
	case "version":
		fmt.Println(version)
		return nil
	case "help", "-h", "--help":
		printUsage()
		return nil
	case "migrate":
		return runMigrate()
	case "admin":
		if len(args) < 2 {
			printUsage()
			return errors.New("missing admin subcommand")
		}
		return runAdmin(args[1:])
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "Usage:")
	fmt.Fprintln(os.Stderr, "  traced serve                   Start the API server (default)")
	fmt.Fprintln(os.Stderr, "  traced migrate                 Apply PostgreSQL migrations")
	fmt.Fprintln(os.Stderr, "  traced admin bootstrap         Create first admin account/workspace/project")
	fmt.Fprintln(os.Stderr, "  traced admin create-user       Create a user with a new workspace")
	fmt.Fprintln(os.Stderr, "  traced admin add-user          Add a user to an existing tenant")
	fmt.Fprintln(os.Stderr, "  traced admin create-project    Create a project in a tenant")
	fmt.Fprintln(os.Stderr, "  traced admin update-project    Update a project's name, slug, or retention")
	fmt.Fprintln(os.Stderr, "  traced admin create-api-key    Issue an API key for a project")
	fmt.Fprintln(os.Stderr, "  traced admin list-tenants      List tenants")
	fmt.Fprintln(os.Stderr, "  traced admin list-projects     List projects in a tenant")
	fmt.Fprintln(os.Stderr, "  traced version                 Print build version")
}

func withAdmin(fn func(ctx context.Context, identity *app.IdentityService, store *postgresadapter.Store) error) error {
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := postgresadapter.ParsePool(ctx, databaseURL, 0, 0)
	if err != nil {
		return err
	}
	store := postgresadapter.New(pool)
	defer store.Close()
	if _, err := postgresadapter.Migrate(ctx, pool); err != nil {
		return err
	}
	identity := app.NewIdentityService(store, system.Clock{}, app.IdentityOptions{
		SessionTTL: 7 * 24 * time.Hour,
		BcryptCost: 12,
	})
	return fn(ctx, identity, store)
}

func runMigrate() error {
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := postgresadapter.ParsePool(ctx, databaseURL, 0, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	applied, err := postgresadapter.Migrate(ctx, pool)
	if err != nil {
		return err
	}
	current, err := postgresadapter.CurrentVersion(ctx, pool)
	if err != nil {
		return err
	}
	fmt.Printf("applied %d migration(s); schema version %d\n", len(applied), current)
	return nil
}

func runAdmin(args []string) error {
	switch args[0] {
	case "bootstrap":
		fs := flag.NewFlagSet("admin bootstrap", flag.ContinueOnError)
		email := fs.String("email", os.Getenv("BOOTSTRAP_EMAIL"), "admin email")
		password := fs.String("password", os.Getenv("BOOTSTRAP_PASSWORD"), "admin password (min 8 chars)")
		name := fs.String("name", os.Getenv("BOOTSTRAP_NAME"), "admin display name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			result, err := identity.BootstrapAdmin(ctx, domain.BootstrapAdmin{Email: *email, Password: *password, Name: *name})
			if err != nil {
				return err
			}
			if !result.Created {
				fmt.Printf("bootstrap: %s already exists (tenant %s, project %s)\n", result.User.Email, result.Tenant.ID, result.Project.ID)
				return nil
			}
			fmt.Printf("created admin %s\n  tenant_id: %s\n  project_id: %s\n", result.User.Email, result.Tenant.ID, result.Project.ID)
			return nil
		})
	case "create-user":
		fs := flag.NewFlagSet("admin create-user", flag.ContinueOnError)
		email := fs.String("email", "", "user email")
		password := fs.String("password", "", "password (min 8 chars)")
		name := fs.String("name", "", "display name")
		tenantName := fs.String("tenant-name", "", "workspace name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			result, err := identity.CreateUserAccount(ctx, *email, *password, *name, *tenantName)
			if err != nil {
				return err
			}
			fmt.Printf("created user %s\n  tenant_id: %s\n  project_id: %s\n", result.User.Email, result.Tenant.ID, result.Project.ID)
			return nil
		})
	case "add-user":
		fs := flag.NewFlagSet("admin add-user", flag.ContinueOnError)
		tenantID := fs.String("tenant-id", "", "tenant id")
		email := fs.String("email", "", "user email")
		password := fs.String("password", "", "password (min 8 chars)")
		name := fs.String("name", "", "display name")
		role := fs.String("role", domain.RoleMember, "owner, admin, member, or viewer")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			user, err := identity.AddUserToTenant(ctx, *tenantID, *email, *password, *name, *role)
			if err != nil {
				return err
			}
			fmt.Printf("added user %s (%s) to tenant %s as %s\n", user.Email, user.ID, *tenantID, *role)
			return nil
		})
	case "create-project":
		fs := flag.NewFlagSet("admin create-project", flag.ContinueOnError)
		tenantID := fs.String("tenant-id", "", "tenant id")
		name := fs.String("name", "", "project name")
		slug := fs.String("slug", "", "project slug (optional)")
		retention := fs.String("retention", "30d", "retention such as 30d, 720h, or forever")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			seconds, err := parseRetention(*retention)
			if err != nil {
				return err
			}
			project, err := identity.AdminCreateProject(ctx, *tenantID, *name, *slug, seconds)
			if err != nil {
				return err
			}
			fmt.Printf("created project %s (%s)\n  id: %s\n", project.Name, project.Slug, project.ID)
			return nil
		})
	case "update-project":
		fs := flag.NewFlagSet("admin update-project", flag.ContinueOnError)
		projectID := fs.String("project-id", "", "project id")
		name := fs.String("name", "", "new project name")
		slug := fs.String("slug", "", "new project slug")
		retention := fs.String("retention", "", "new retention such as 30d, 720h, or forever")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		set := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			var update domain.ProjectUpdate
			if set["name"] {
				update.Name = name
			}
			if set["slug"] {
				update.Slug = slug
			}
			if set["retention"] {
				seconds, err := parseRetention(*retention)
				if err != nil {
					return err
				}
				update.RetentionSet = true
				update.RetentionSeconds = seconds
			}
			if update.Name == nil && update.Slug == nil && !update.RetentionSet {
				return errors.New("provide at least one of --name, --slug, or --retention")
			}
			project, err := identity.AdminUpdateProject(ctx, *projectID, update)
			if err != nil {
				return err
			}
			fmt.Printf("updated project %s (%s)\n  id: %s\n", project.Name, project.Slug, project.ID)
			return nil
		})
	case "create-api-key":
		fs := flag.NewFlagSet("admin create-api-key", flag.ContinueOnError)
		projectID := fs.String("project-id", "", "project id")
		name := fs.String("name", "admin key", "key name")
		scopes := fs.String("scopes", "ingest,read", "comma-separated scopes: ingest, read")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			parsedScopes := splitScopes(*scopes)
			key, raw, err := identity.AdminCreateAPIKey(ctx, *projectID, *name, parsedScopes)
			if err != nil {
				return err
			}
			fmt.Printf("created API key %s\n  key_id: %s\n  key: %s\n  scopes: %s\n\nStore this key now; it cannot be shown again.\n",
				key.Name, key.ID, raw, strings.Join(key.Scopes, ", "))
			return nil
		})
	case "list-tenants":
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			tenants, err := identity.AdminListTenants(ctx)
			if err != nil {
				return err
			}
			for _, tenant := range tenants {
				fmt.Printf("%s\t%s\t%s\n", tenant.ID, tenant.Slug, tenant.Name)
			}
			return nil
		})
	case "list-projects":
		fs := flag.NewFlagSet("admin list-projects", flag.ContinueOnError)
		tenantID := fs.String("tenant-id", "", "tenant id")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return withAdmin(func(ctx context.Context, identity *app.IdentityService, _ *postgresadapter.Store) error {
			projects, err := identity.ListTenantProjects(ctx, *tenantID)
			if err != nil {
				return err
			}
			for _, project := range projects {
				retention := "forever"
				if project.RetentionSeconds != nil {
					retention = (time.Duration(*project.RetentionSeconds) * time.Second).String()
				}
				fmt.Printf("%s\t%s\t%s\tretention=%s\n", project.ID, project.Slug, project.Name, retention)
			}
			return nil
		})
	default:
		printUsage()
		return fmt.Errorf("unknown admin subcommand %q", args[0])
	}
}

func splitScopes(raw string) []string {
	var scopes []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			scopes = append(scopes, trimmed)
		}
	}
	return scopes
}

func parseRetention(raw string) (*int64, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "", "forever", "keep", "none", "null":
		return nil, nil
	case "0":
		return nil, nil
	}
	var duration time.Duration
	var err error
	if strings.HasSuffix(value, "d") {
		days, parseErr := time.ParseDuration(strings.TrimSuffix(value, "d") + "h")
		if parseErr != nil {
			return nil, fmt.Errorf("invalid retention %q: use e.g. 30d, 720h, or forever", raw)
		}
		duration = days * 24
	} else {
		duration, err = time.ParseDuration(value)
		if err != nil {
			return nil, fmt.Errorf("invalid retention %q: use e.g. 30d, 720h, or forever", raw)
		}
	}
	if duration <= 0 {
		return nil, fmt.Errorf("retention %q must be positive or forever", raw)
	}
	seconds := int64(duration / time.Second)
	if err := domain.ValidateRetentionSeconds(&seconds); err != nil {
		return nil, err
	}
	return &seconds, nil
}

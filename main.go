// Command stockist-finder-website is a public website that shows consumers the
// nearest shops selling a brand.
package main

import (
	"context"
	"log"
	"os"

	"zenvosoft.com/stockist-finder-website/internal/domain"
	"zenvosoft.com/stockist-finder-website/internal/handlers"
	"zenvosoft.com/stockist-finder-website/internal/platform/auth"
	"zenvosoft.com/stockist-finder-website/internal/platform/web"
	"zenvosoft.com/stockist-finder-website/ui"
)

func main() {
	cfg := web.Config{
		Name:    "Stockist Finder",
		Tagline: "Find a shop near you",
		Accent:  "#9d174d",
		Port:    8145,
		RoleNames: map[string]string{
			auth.Viewer:     "Reader",
			auth.Operator:   "Shop editor",
			auth.Supervisor: "Site manager",
		},
		Nav: []web.NavItem{
			{Label: "Overview", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Shops", Path: "/shops", Role: auth.Viewer},
			{Label: "Messages", Path: "/messages", Role: auth.Operator},
			{Label: "Demand", Path: "/demand", Role: auth.Viewer},
			{Label: "Products", Path: "/products", Role: auth.Viewer},
			{Label: "Places", Path: "/places", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
			{Label: "View the website", Path: "/stores", Role: auth.Viewer},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	}
	// The name and colour of the brand are part of every public page.
	if v := os.Getenv("SITE_NAME"); v != "" {
		cfg.Name = v
	}
	if v := os.Getenv("SITE_COLOR"); v != "" {
		cfg.Accent = v
	}
	app, err := web.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc, cfg.Name)
	app.OnStart(func(ctx context.Context) error {
		go svc.Work(ctx, func(err error) {
			if err != nil && ctx.Err() == nil {
				app.Log.Error("background work", "error", err)
			}
		})
		return nil
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

package auth

import (
	"net/http"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/authjwt"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/gofiber/fiber/v3"
)

// Routes mounts the auth API under /api/v1/auth.
func Routes(app fiber.Router, svc *Service, tokens *authjwt.Manager) {
	g := app.Group("/api/v1/auth")

	g.Post("/register", func(c fiber.Ctx) error {
		var in Credentials
		if err := httpx.DecodeJSON(c, &in); err != nil {
			return err
		}
		s, err := svc.Register(c.Context(), in)
		if err != nil {
			return err
		}
		return c.Status(http.StatusCreated).JSON(s)
	})

	g.Post("/login", func(c fiber.Ctx) error {
		var in Credentials
		if err := httpx.DecodeJSON(c, &in); err != nil {
			return err
		}
		s, err := svc.Login(c.Context(), in)
		if err != nil {
			return err
		}
		return c.JSON(s)
	})

	g.Get("/me", tokens.Middleware(), func(c fiber.Ctx) error {
		claims, ok := authjwt.FromCtx(c)
		if !ok {
			return apierr.ErrUnauthorized
		}
		u, err := svc.Me(c.Context(), claims.UserID())
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"user": u})
	})
}

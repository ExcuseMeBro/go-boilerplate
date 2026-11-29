package notes

import (
	"net/http"
	"strconv"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/authjwt"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/gofiber/fiber/v3"
)

// Routes mounts the notes API under /api/v1/notes; every route needs a token.
func Routes(app fiber.Router, svc *Service, tokens *authjwt.Manager) {
	g := app.Group("/api/v1/notes", tokens.Middleware())

	g.Get("/", func(c fiber.Ctx) error {
		limit, err1 := queryInt(c, "limit", 20)
		offset, err2 := queryInt(c, "offset", 0)
		if err1 != nil || err2 != nil {
			return apierr.Validation(map[string]string{"limit": "must be an integer", "offset": "must be an integer"})
		}
		items, err := svc.List(c.Context(), owner(c), limit, offset)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"items": items, "limit": limit, "offset": offset})
	})

	g.Post("/", func(c fiber.Ctx) error {
		var in Input
		if err := httpx.DecodeJSON(c, &in); err != nil {
			return err
		}
		n, err := svc.Create(c.Context(), owner(c), in)
		if err != nil {
			return err
		}
		return c.Status(http.StatusCreated).JSON(n)
	})

	g.Get("/:id", func(c fiber.Ctx) error {
		n, err := svc.Get(c.Context(), owner(c), c.Params("id"))
		if err != nil {
			return err
		}
		return c.JSON(n)
	})

	g.Patch("/:id", func(c fiber.Ctx) error {
		var in Input
		if err := httpx.DecodeJSON(c, &in); err != nil {
			return err
		}
		n, err := svc.Update(c.Context(), owner(c), c.Params("id"), in)
		if err != nil {
			return err
		}
		return c.JSON(n)
	})

	g.Delete("/:id", func(c fiber.Ctx) error {
		if err := svc.Delete(c.Context(), owner(c), c.Params("id")); err != nil {
			return err
		}
		return c.SendStatus(http.StatusNoContent)
	})
}

// owner is always set: the group middleware rejects requests without claims.
func owner(c fiber.Ctx) string {
	claims, _ := authjwt.FromCtx(c)
	return claims.UserID()
}

func queryInt(c fiber.Ctx, key string, def int) (int, error) {
	v := c.Query(key)
	if v == "" {
		return def, nil
	}
	return strconv.Atoi(v)
}

package api

import (
	"slices"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// The numbers are GitLab's, and so are the columns: a user keeps the choices made there.
const appearance = "theme_id integer Theme: 3 default, 1 indigo, 4 blue, 5 green, 9 red, 2 gray\ncolor_mode_id integer Mode: 1 light, 2 dark, 3 the one of the system\ncolor_scheme_id integer Colors of the code in light mode: 1 light, 2 dark, 3 solarized light, 4 solarized dark, 5 monokai, 6 none, 7 dracula\ndark_color_scheme_id integer Colors of the code in dark mode"

var (
	// 6, 7, 8 and 10 were light variants, 11 a dark mode: GitLab still accepts them.
	themes  = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	modes   = []int64{1, 2, 3}
	schemes = []int64{1, 2, 3, 4, 5, 6, 7}
)

func themeOf(u *core.User) int64 {
	if u.ThemeID == nil {
		return 3
	}
	return *u.ThemeID
}

func darkSchemeOf(u *core.User) int64 {
	if u.DarkColorSchemeID == nil {
		return 2
	}
	return *u.DarkColorSchemeID
}

// setAppearance saves the choices which are in the request.
func (s *API) setAppearance(c *C, id int64) error {
	chosen := map[string]*int64{}
	for name, valid := range map[string][]int64{"theme_id": themes, "color_mode_id": modes, "color_scheme_id": schemes, "dark_color_scheme_id": schemes} {
		if !c.P.Has(name) {
			continue
		}
		v := c.P.Int64(name, 0)
		if !slices.Contains(valid, v) {
			return httpx.BadRequest(name + " does not have a valid value")
		}
		chosen[name] = &v
	}
	if len(chosen) == 0 {
		return nil
	}
	if _, err := s.Pool.Exec(c.R.Context(), `UPDATE users SET theme_id = coalesce($2, theme_id), color_mode_id = coalesce($3, color_mode_id), color_scheme_id = coalesce($4, color_scheme_id), updated_at = now() WHERE id = $1`,
		id, chosen["theme_id"], chosen["color_mode_id"], chosen["color_scheme_id"]); err != nil {
		return err
	}
	if chosen["dark_color_scheme_id"] == nil {
		return nil
	}
	_, err := s.Pool.Exec(c.R.Context(), `INSERT INTO user_preferences (user_id, dark_color_scheme_id, created_at, updated_at) VALUES ($1, $2, now(), now())
		ON CONFLICT (user_id) DO UPDATE SET dark_color_scheme_id = excluded.dark_color_scheme_id, updated_at = now()`, id, chosen["dark_color_scheme_id"])
	return err
}

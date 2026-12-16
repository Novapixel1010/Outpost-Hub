// Package tandoor reads tonight's supper from Tandoor Recipes: the day's
// meal plan (GET <base>/api/meal-plan/) and, for a planned recipe, its
// ingredients and steps (GET <base>/api/recipe/<id>/), with an API token
// as a Bearer token. The token never leaves this server.
package tandoor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// Timeout bounds one request to Tandoor.
	Timeout = 5 * time.Second
	// MaxJSON caps one response.
	MaxJSON = 4 << 20
	// DateLayout is the YYYY-MM-DD form of a day.
	DateLayout = "2006-01-02"

	// Limits on what is kept of a recipe (it is cached in SQLite and sent
	// to the wall).
	MaxRecipes     = 6
	MaxIngredients = 150
	MaxSteps       = 80
	MaxNameLen     = 200
	MaxTextLen     = 4000
	MaxSupperLen   = 300
)

// ErrUnauthorized is a 401 or 403 from Tandoor.
var ErrUnauthorized = errors.New("Tandoor refused the API token (401 Unauthorized): make one in Tandoor under Settings → API")

// StatusError is any other HTTP error from Tandoor.
type StatusError struct {
	Code int
	Path string
}

func (e *StatusError) Error() string {
	if e.Code == http.StatusNotFound {
		return fmt.Sprintf("Tandoor answered 404 Not Found for %s (is the address Tandoor's?)", e.Path)
	}
	return fmt.Sprintf("Tandoor answered %d %s for %s", e.Code, http.StatusText(e.Code), e.Path)
}

// NormalizeURL checks Tandoor's address and returns its base, without a
// trailing slash or /api.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if raw == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter Tandoor's address, like https://recipes.example.com")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the Tandoor address can't have a user name, ? query or # fragment")
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// Client talks to one Tandoor.
type Client struct {
	HTTP  *http.Client
	Base  string // as NormalizeURL returns it
	Token string
}

func (c Client) get(ctx context.Context, path string, q url.Values, into any) error {
	u := c.Base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: Timeout}
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach Tandoor: %w", errors.Unwrap(err))
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxJSON+1))
	if err != nil {
		return fmt.Errorf("couldn't read Tandoor's answer: %w", err)
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return ErrUnauthorized
	case res.StatusCode != http.StatusOK:
		return &StatusError{Code: res.StatusCode, Path: path}
	case len(body) > MaxJSON:
		return errors.New("Tandoor's answer is too big")
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("Tandoor's answer for %s isn't what was expected (is the address Tandoor's?)", path)
	}
	return nil
}

// Num is a number Tandoor may send as a number or a string ("1.5",
// "1,5"); null and "" are 0.
type Num float64

func (n *Num) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*n = 0
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
		if s == "" {
			*n = 0
			return nil
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		*n = Num(f)
		return nil
	}
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	*n = Num(f)
	return nil
}

type named struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	PluralName string `json:"plural_name"`
}

type apiMeal struct {
	ID           int    `json:"id"`
	Title        string `json:"title"`
	Note         string `json:"note"`
	FromDate     string `json:"from_date"`
	ToDate       string `json:"to_date"`
	MealType     *named `json:"meal_type"`
	MealTypeName string `json:"meal_type_name"`
	Recipe       *named `json:"recipe"`
	RecipeName   string `json:"recipe_name"`
}

// Meal is one meal-plan entry.
type Meal struct {
	ID         int
	Title      string // the entry's title, else its recipe's name, else its note's first line
	MealType   string
	RecipeID   int // 0: no recipe (a note or a title only)
	RecipeName string
	From, To   string // YYYY-MM-DD
}

// mealList is /api/meal-plan/'s answer: a page ({"results": [...]}) or a
// plain array.
type mealList []apiMeal

func (l *mealList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, (*[]apiMeal)(l))
	}
	var page struct {
		Results []apiMeal `json:"results"`
	}
	if err := json.Unmarshal(b, &page); err != nil {
		return err
	}
	*l = page.Results
	return nil
}

// MealsOn lists the meal-plan entries that cover day (in day's location),
// in Tandoor's order.
//
// Tandoor filters both from_date and to_date against an entry's end date,
// so the query reaches a week ahead and entries are kept when they start
// on or before day and end on or after it.
func (c Client) MealsOn(ctx context.Context, day time.Time) ([]Meal, error) {
	today := day.Format(DateLayout)
	q := url.Values{
		"from_date": {today},
		"to_date":   {day.AddDate(0, 0, 7).Format(DateLayout)},
		"page_size": {"100"},
	}
	var list mealList
	if err := c.get(ctx, "/api/meal-plan/", q, &list); err != nil {
		return nil, err
	}
	var out []Meal
	for _, m := range list {
		from, to := dateOf(m.FromDate), dateOf(m.ToDate)
		if to == "" {
			to = from
		}
		if from == "" || from > today || to < today {
			continue
		}
		meal := Meal{ID: m.ID, From: from, To: to, MealType: strings.TrimSpace(m.MealTypeName)}
		if m.MealType != nil && strings.TrimSpace(m.MealType.Name) != "" {
			meal.MealType = strings.TrimSpace(m.MealType.Name)
		}
		if m.Recipe != nil && m.Recipe.ID > 0 {
			meal.RecipeID = m.Recipe.ID
			meal.RecipeName = oneLine(firstNonEmpty(m.Recipe.Name, m.RecipeName))
		}
		meal.Title = oneLine(firstNonEmpty(m.Title, meal.RecipeName, firstLine(m.Note)))
		if meal.Title == "" {
			continue
		}
		out = append(out, meal)
	}
	return out, nil
}

// dateOf is the YYYY-MM-DD part of a date or date-time ("2026-12-16",
// "2026-12-16T18:00:00+01:00").
func dateOf(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 10 {
		return ""
	}
	if _, err := time.Parse(DateLayout, s[:10]); err != nil {
		return ""
	}
	return s[:10]
}

// PickSupper keeps the meals whose meal type matches mealType (case
// aside; "Dinner" and "Supper" match each other). With no match, or no
// mealType, it keeps them all.
func PickSupper(meals []Meal, mealType string) []Meal {
	want := strings.ToLower(strings.TrimSpace(mealType))
	if want == "" {
		return meals
	}
	match := func(t string) bool {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == want {
			return true
		}
		evening := map[string]bool{"dinner": true, "supper": true}
		return evening[t] && evening[want]
	}
	var out []Meal
	for _, m := range meals {
		if match(m.MealType) {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return meals
	}
	return out
}

// Ingredient is one line of a recipe's ingredients. A header (Header)
// names a group and has only Food.
type Ingredient struct {
	Amount string `json:"amount,omitempty"`
	Unit   string `json:"unit,omitempty"`
	Food   string `json:"food"`
	Note   string `json:"note,omitempty"`
	Header bool   `json:"header,omitempty"`
}

// Step is one cooking step.
type Step struct {
	Name    string `json:"name,omitempty"`
	Text    string `json:"text,omitempty"`
	Minutes int    `json:"minutes,omitempty"`
}

// Recipe is what the wall shows of a recipe.
type Recipe struct {
	RecipeID     int          `json:"recipe_id"`
	Name         string       `json:"name"`
	Servings     float64      `json:"servings,omitempty"`
	ServingsText string       `json:"servings_text,omitempty"`
	WorkingTime  int          `json:"working_time,omitempty"` // minutes
	WaitingTime  int          `json:"waiting_time,omitempty"` // minutes
	Ingredients  []Ingredient `json:"ingredients"`
	Steps        []Step       `json:"steps"`
}

type apiIngredient struct {
	Food         *named `json:"food"`
	Unit         *named `json:"unit"`
	Amount       Num    `json:"amount"`
	Note         string `json:"note"`
	Order        int    `json:"order"`
	IsHeader     bool   `json:"is_header"`
	NoAmount     bool   `json:"no_amount"`
	OriginalText string `json:"original_text"`
}

type apiStep struct {
	Name         string          `json:"name"`
	Instruction  string          `json:"instruction"`
	Text         string          `json:"text"`
	Ingredients  []apiIngredient `json:"ingredients"`
	Time         int             `json:"time"`
	Order        int             `json:"order"`
	ShowAsHeader bool            `json:"show_as_header"`
}

type apiRecipe struct {
	ID           int       `json:"id"`
	Name         string    `json:"name"`
	Servings     Num       `json:"servings"`
	ServingsText string    `json:"servings_text"`
	WorkingTime  Num       `json:"working_time"`
	WaitingTime  Num       `json:"waiting_time"`
	Steps        []apiStep `json:"steps"`
}

// Recipe fetches one recipe's ingredients and steps.
func (c Client) Recipe(ctx context.Context, id int) (Recipe, error) {
	var r apiRecipe
	if err := c.get(ctx, "/api/recipe/"+strconv.Itoa(id)+"/", nil, &r); err != nil {
		return Recipe{}, err
	}
	if r.ID == 0 {
		r.ID = id
	}
	return normalize(r), nil
}

// normalize turns Tandoor's recipe into the wall's: the ingredients of
// every step (in order, exact repeats dropped) above the ordered steps.
func normalize(r apiRecipe) Recipe {
	out := Recipe{
		RecipeID:     r.ID,
		Name:         clip(oneLine(r.Name), MaxNameLen),
		Servings:     float64(r.Servings),
		ServingsText: clip(oneLine(r.ServingsText), 40),
		WorkingTime:  int(math.Round(float64(r.WorkingTime))),
		WaitingTime:  int(math.Round(float64(r.WaitingTime))),
		Ingredients:  []Ingredient{},
		Steps:        []Step{},
	}
	steps := append([]apiStep(nil), r.Steps...)
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].Order < steps[j].Order })
	seen := map[Ingredient]bool{}
	for _, st := range steps {
		ings := append([]apiIngredient(nil), st.Ingredients...)
		sort.SliceStable(ings, func(i, j int) bool { return ings[i].Order < ings[j].Order })
		var mine []Ingredient // this step's, for {{ ingredients[n] }}
		for _, in := range ings {
			ing := ingredient(in)
			mine = append(mine, ing)
			if ing.Food == "" || seen[ing] || len(out.Ingredients) >= MaxIngredients {
				continue
			}
			seen[ing] = true
			out.Ingredients = append(out.Ingredients, ing)
		}
		text := firstNonEmpty(st.Instruction, st.Text)
		s := Step{
			Name:    clip(oneLine(st.Name), MaxNameLen),
			Text:    clip(plainText(fillTemplate(text, mine)), MaxTextLen),
			Minutes: st.Time,
		}
		if st.ShowAsHeader && s.Text == "" && s.Name == "" {
			continue
		}
		if s.Name == "" && s.Text == "" {
			continue
		}
		if s.Minutes < 0 {
			s.Minutes = 0
		}
		if len(out.Steps) < MaxSteps {
			out.Steps = append(out.Steps, s)
		}
	}
	return out
}

func ingredient(in apiIngredient) Ingredient {
	var food string
	if in.Food != nil {
		food = in.Food.Name
		if in.Amount > 1 && strings.TrimSpace(in.Food.PluralName) != "" {
			food = in.Food.PluralName
		}
	}
	if in.IsHeader {
		return Ingredient{Food: clip(oneLine(firstNonEmpty(in.Note, food, in.OriginalText)), MaxNameLen), Header: true}
	}
	ing := Ingredient{Food: clip(oneLine(food), MaxNameLen), Note: clip(oneLine(in.Note), MaxNameLen)}
	if ing.Food == "" {
		// An unparsed line: show it as it was written.
		ing.Food, ing.Note = clip(oneLine(firstNonEmpty(in.OriginalText, in.Note)), MaxNameLen), ""
		return ing
	}
	if !in.NoAmount && in.Amount > 0 {
		ing.Amount = Amount(float64(in.Amount))
	}
	if in.Unit != nil {
		ing.Unit = in.Unit.Name
		if in.Amount > 1 && strings.TrimSpace(in.Unit.PluralName) != "" {
			ing.Unit = in.Unit.PluralName
		}
		ing.Unit = clip(oneLine(ing.Unit), 60)
	}
	return ing
}

// Amount writes a quantity the way a cook reads it: 0.5 → "½",
// 1.25 → "1¼", 2 → "2", 0.3 → "0.3".
func Amount(f float64) string {
	if f <= 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	whole, frac := math.Floor(f), f-math.Floor(f)
	fractions := []struct {
		v float64
		s string
	}{{0.25, "¼"}, {1.0 / 3, "⅓"}, {0.5, "½"}, {2.0 / 3, "⅔"}, {0.75, "¾"}}
	for _, fr := range fractions {
		if math.Abs(frac-fr.v) < 0.004 {
			if whole == 0 {
				return fr.s
			}
			return strconv.FormatFloat(whole, 'f', -1, 64) + fr.s
		}
	}
	if frac < 0.005 {
		return strconv.FormatFloat(whole, 'f', -1, 64)
	}
	return strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64)
}

// fillTemplate fills in Tandoor's step templates for the step's own
// ingredients: {{ ingredients[0] }}, {{ ingredients[0].food }}, .unit,
// .amount, .note. Anything else in {{ }} is left out.
var templateRE = regexp.MustCompile(`\{\{\s*([^{}]*?)\s*\}\}`)
var ingredientRefRE = regexp.MustCompile(`^ingredients\[(\d+)\](?:\.(\w+))?$`)

func fillTemplate(s string, ings []Ingredient) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	return templateRE.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.TrimSpace(templateRE.FindStringSubmatch(m)[1])
		ref := ingredientRefRE.FindStringSubmatch(strings.ReplaceAll(inner, " ", ""))
		if ref == nil {
			return ""
		}
		i, _ := strconv.Atoi(ref[1])
		if i < 0 || i >= len(ings) {
			return ""
		}
		in := ings[i]
		switch ref[2] {
		case "food":
			return in.Food
		case "unit":
			return in.Unit
		case "amount":
			return in.Amount
		case "note":
			return in.Note
		case "":
			return strings.Join(strings.Fields(in.Amount+" "+in.Unit+" "+in.Food), " ")
		}
		return ""
	})
}

// plainText turns a step's Markdown into plain lines: no heading marks,
// emphasis, links' addresses or images; at most one blank line in a row.
var (
	mdImage    = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	mdLink     = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdEmphasis = regexp.MustCompile(`(\*\*|__|\*|~~)`)
	mdHeading  = regexp.MustCompile(`^\s{0,3}#{1,6}\s*`)
	mdHTML     = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	mdBullet   = regexp.MustCompile(`^\s*[-*+]\s+`)
)

func plainText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = mdImage.ReplaceAllString(s, "$1")
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdHTML.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	out := lines[:0]
	blank := false
	for _, l := range lines {
		l = mdHeading.ReplaceAllString(l, "")
		l = mdBullet.ReplaceAllString(l, "• ")
		l = mdEmphasis.ReplaceAllString(l, "")
		l = strings.TrimRight(strings.Map(func(r rune) rune {
			if r == '\t' {
				return ' '
			}
			if r < 0x20 {
				return -1
			}
			return r
		}, l), " ")
		if strings.TrimSpace(l) == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// Supper is tonight's supper from Tandoor.
type Supper struct {
	Title    string   // "" when nothing is planned for the day
	Recipes  []Recipe // the planned recipes whose details loaded
	Meals    int      // how many entries make up Title
	Missing  int      // planned recipes whose details didn't load
	FirstErr error    // why the first of those didn't load
}

// Supper reads day's supper: the meal plan's entries for mealType (or the
// day's entries, if none match), and each planned recipe's details. A
// recipe that doesn't load leaves its title in place (Missing counts it).
func (c Client) Supper(ctx context.Context, day time.Time, mealType string) (Supper, error) {
	meals, err := c.MealsOn(ctx, day)
	if err != nil {
		return Supper{}, err
	}
	meals = PickSupper(meals, mealType)
	var out Supper
	var titles []string
	seenTitle, seenRecipe := map[string]bool{}, map[int]bool{}
	for _, m := range meals {
		if k := strings.ToLower(m.Title); !seenTitle[k] {
			seenTitle[k] = true
			titles = append(titles, m.Title)
		}
		if m.RecipeID == 0 || seenRecipe[m.RecipeID] || len(seenRecipe) >= MaxRecipes {
			continue
		}
		seenRecipe[m.RecipeID] = true
		r, err := c.Recipe(ctx, m.RecipeID)
		if err != nil {
			out.Missing++
			if out.FirstErr == nil {
				out.FirstErr = err
			}
			continue
		}
		if r.Name == "" {
			r.Name = clip(firstNonEmpty(m.RecipeName, m.Title), MaxNameLen)
		}
		out.Recipes = append(out.Recipes, r)
	}
	out.Meals = len(titles)
	out.Title = clip(strings.Join(titles, " & "), MaxSupperLen)
	return out, nil
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = plainText(l)
		if strings.TrimSpace(l) != "" {
			return l
		}
	}
	return ""
}

func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r < 0x20 || r == 0x7f }), " ")
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

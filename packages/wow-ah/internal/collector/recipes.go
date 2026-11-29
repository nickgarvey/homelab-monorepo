package collector

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"homelab/wow-ah/internal/recipes"
	"homelab/wow-ah/internal/snapshot"
)

// RecipeState is the recipe crawl's progress. A crawl is a work queue: the
// profession index adds professions, each profession its skill tiers, each
// tier its recipes. The queue is saved with the state, so a restart carries
// on where the last saved cycle stopped.
type RecipeState struct {
	Version   string    `json:"version"`    // static namespace of the last complete crawl
	LastCrawl time.Time `json:"last_crawl"` // when it finished
	Count     int       `json:"count"`      // recipes it stored

	CrawlVersion string       `json:"crawl_version"` // non-empty while a crawl runs
	CrawlStarted time.Time    `json:"crawl_started"`
	CrawlStored  int          `json:"crawl_stored"`
	Queue        []RecipeTask `json:"queue"`
}

// Kinds of RecipeTask.
const (
	taskIndex      = "index"
	taskProfession = "profession"
	taskTier       = "tier"
	taskRecipe     = "recipe"
)

// RecipeTask is one request of a crawl. For a tier, Place has its profession;
// for a recipe, the whole place it was listed at.
type RecipeTask struct {
	Kind  string        `json:"k"`
	ID    int32         `json:"id,omitempty"`
	Place recipes.Place `json:"at"`
	Fails int           `json:"f,omitempty"`
}

// recipeMaxFails: a task that fails this many times (in separate cycles) is
// dropped, so one broken document cannot hold the crawl open.
const recipeMaxFails = 3

func (t RecipeTask) path() (endpoint, path string) {
	switch t.Kind {
	case taskIndex:
		return "profession", "/data/wow/profession/index"
	case taskProfession:
		return "profession", "/data/wow/profession/" + strconv.Itoa(int(t.ID))
	case taskTier:
		return "profession", "/data/wow/profession/" + strconv.Itoa(int(t.Place.ProfessionID)) +
			"/skill-tier/" + strconv.Itoa(int(t.ID))
	}
	return "recipe", "/data/wow/recipe/" + strconv.Itoa(int(t.ID))
}

// refreshRecipes starts a crawl when the static namespace differs from the
// last complete crawl's (or there has been none), and runs at most budget of
// its requests, paced with the item lookups.
func (c *Collector) refreshRecipes(ctx context.Context, budget int) error {
	r := &c.st.Recipes
	if ns := c.st.StaticNamespace; ns != "" && ns != r.Version && ns != r.CrawlVersion {
		c.Log.Info("recipe data version changed; crawling every recipe", "from", r.Version, "to", ns)
		*r = RecipeState{Version: r.Version, LastCrawl: r.LastCrawl, Count: r.Count,
			CrawlVersion: ns, CrawlStarted: c.now(), Queue: []RecipeTask{{Kind: taskIndex}}}
	}
	if r.CrawlVersion == "" {
		return nil
	}

	var records []recipes.Record
	var stored, retry []RecipeTask // the tasks behind records; failed tasks, for the next cycle
	var err error
	for n := 0; len(r.Queue) > 0 && n < budget; n++ {
		if err = c.slow.wait(ctx); err != nil {
			break
		}
		task := r.Queue[0]
		r.Queue = r.Queue[1:]
		rec, more, terr := c.crawl(ctx, task)
		if terr != nil {
			if fatal(terr) {
				r.Queue = append([]RecipeTask{task}, r.Queue...)
				err = terr
				break
			}
			task.Fails++
			if task.Fails < recipeMaxFails {
				retry = append(retry, task)
			} else {
				c.Metrics.recipeTasksDropped.Inc()
			}
			c.Log.Error("recipe crawl request failed", "kind", task.Kind, "id", task.ID, "fails", task.Fails, "error", terr)
			continue
		}
		r.Queue = appendNew(r.Queue, more)
		if rec != nil {
			records = append(records, *rec)
			stored = append(stored, task)
		}
	}
	r.Queue = append(r.Queue, retry...)
	if len(records) > 0 {
		pq, perr := snapshot.Parquet(records)
		if perr == nil {
			perr = c.Blob.Put(ctx, recipes.Key(c.now()), pq, "application/vnd.apache.parquet")
		}
		if perr != nil {
			// Not stored: fetch them again.
			r.Queue = append(stored, r.Queue...)
			return fmt.Errorf("recipe records: %w", perr)
		}
		r.CrawlStored += len(records)
		c.Metrics.recipesFetched.Add(float64(len(records)))
		c.Log.Info("recipe records", "count", len(records), "pending", len(r.Queue))
	}
	if err != nil {
		return err
	}
	if len(r.Queue) == 0 {
		r.Version, r.LastCrawl, r.Count = r.CrawlVersion, c.now(), r.CrawlStored
		r.CrawlVersion, r.CrawlStarted, r.CrawlStored, r.Queue = "", time.Time{}, 0, nil
		c.Log.Info("recipe crawl done", "version", r.Version, "recipes", r.Count)
	}
	return nil
}

// appendNew appends tasks, leaving out recipes already queued (a recipe
// listed in two categories is fetched once, at the first).
func appendNew(q, more []RecipeTask) []RecipeTask {
	if len(more) == 0 {
		return q
	}
	queued := map[int32]bool{}
	for _, t := range q {
		if t.Kind == taskRecipe {
			queued[t.ID] = true
		}
	}
	for _, t := range more {
		if t.Kind == taskRecipe {
			if queued[t.ID] {
				continue
			}
			queued[t.ID] = true
		}
		q = append(q, t)
	}
	return q
}

// crawl runs one task: a recipe gives a record, the others more tasks. A
// 404 drops the task.
func (c *Collector) crawl(ctx context.Context, t RecipeTask) (*recipes.Record, []RecipeTask, error) {
	endpoint, path := t.path()
	resp, err := c.API.Get(ctx, endpoint, path, c.API.StaticNamespace(), time.Time{})
	if err != nil {
		return nil, nil, err
	}
	if resp.Status == http.StatusNotFound {
		c.Log.Warn("recipe crawl: 404", "kind", t.Kind, "id", t.ID)
		return nil, nil, nil
	}
	var more []RecipeTask
	switch t.Kind {
	case taskIndex:
		ps, err := recipes.ParseIndex(resp.Body)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range ps {
			if !recipes.Skip(p) {
				more = append(more, RecipeTask{Kind: taskProfession, ID: p.ID})
			}
		}
	case taskProfession:
		p, tiers, err := recipes.ParseProfession(resp.Body)
		if err != nil {
			return nil, nil, err
		}
		for _, tier := range tiers {
			more = append(more, RecipeTask{Kind: taskTier, ID: tier.ID,
				Place: recipes.Place{ProfessionID: t.ID, Profession: p.Name}})
		}
	case taskTier:
		tier, cats, err := recipes.ParseSkillTier(resp.Body)
		if err != nil {
			return nil, nil, err
		}
		for _, cat := range cats {
			for _, rc := range cat.Recipes {
				more = append(more, RecipeTask{Kind: taskRecipe, ID: rc.ID, Place: recipes.Place{
					ProfessionID: t.Place.ProfessionID, Profession: t.Place.Profession,
					SkillTierID: t.ID, SkillTier: tier.Name, Category: cat.Name}})
			}
		}
	case taskRecipe:
		rec, err := recipes.Parse(resp.Body, t.Place, resp.Namespace, resp.LastModified, c.now())
		if err != nil {
			return nil, nil, err
		}
		return &rec, nil, nil
	}
	return nil, more, nil
}

// pacer spaces the slow lane's requests (item lookups, the recipe crawl) at
// ItemRate, across both.
type pacer struct {
	every time.Duration
	next  time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	if d := time.Until(p.next); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	p.next = time.Now().Add(p.every)
	return nil
}

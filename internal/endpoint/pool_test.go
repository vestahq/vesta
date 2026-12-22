package endpoint

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fit"
)

// poolHarness serves the Pool "auto" = coder-3d (64k, text), inkling (256k, vision) on gpu-a, and "away" = elsewhere,
// whose card gpu-a lacks. Its engine refuses connections, so a request ends at once after Acquire.
func poolHarness(active string) *harness {
	cat := testCatalog()
	cat.Launches["basalt"] = cookbook.Launch{ID: "basalt", Engine: "basalt", Ctx: 262144, Vision: true}
	cat.Launches["llamacpp-inkling"] = cookbook.Launch{ID: "llamacpp-inkling", Engine: "llama.cpp", Ctx: 65536}
	cat.Pools = cookbooktest.Pools(map[string][]string{"auto": {"coder-3d", "inkling"}, "away": {"elsewhere"}})
	h := newHarness("http://127.0.0.1:1")
	h.srv.deps.Catalog = cookbook.NewLive(cat)
	if active != "" {
		h.mgr.active = deploy.Status{Name: "d", Recipe: active, State: deploy.Ready}
	}
	return h
}

// acquired is the recipe the request's first Acquire asked for.
func acquired(t *testing.T, h *harness) string {
	t.Helper()
	if len(h.mgr.calls) == 0 {
		t.Fatal("no Acquire")
	}
	return strings.Fields(h.mgr.calls[0])[0]
}

// lastPool is the Pool and reason of the last Request record.
func lastPool(t *testing.T, h *harness) (recipe, pool, reason string) {
	t.Helper()
	if len(h.rec.reqs) == 0 {
		t.Fatal("no request recorded")
	}
	q := h.rec.reqs[len(h.rec.reqs)-1]
	return q.Recipe, q.Pool, q.PoolReason
}

const textChat = `{"model":"auto","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`

func TestPoolStaysOnTheActiveMember(t *testing.T) {
	h := poolHarness(idBasalt) // inkling, second in the list, holds the card
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idBasalt {
		t.Fatalf("acquired %s, want the active %s (no switch)", got, idBasalt)
	}
	if r, p, why := lastPool(t, h); r != idBasalt || p != "auto" || why != poolReady {
		t.Fatalf("record = %s %s %s", r, p, why)
	}
}

func TestPoolLoadsTheFirstMemberWhenTheActiveOneIsNotAMember(t *testing.T) {
	h := poolHarness("other-card/x.y")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want the first member %s", got, idCoder)
	}
	if _, _, why := lastPool(t, h); why != poolFirst {
		t.Fatalf("reason %q, want first", why)
	}
}

func TestPoolSendsImagesOnlyToAMemberWithVision(t *testing.T) {
	bodies := map[string]string{
		"/v1/chat/completions": `{"model":"auto","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`,
		"/v1/messages":         `{"model":"auto","max_tokens":64,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}`,
		"/v1/responses":        `{"model":"auto","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]}]}`,
	}
	for path, body := range bodies {
		h := poolHarness(idCoder) // the active member has no vision
		h.do("POST", path, "Bearer key-omp", body)
		if got := acquired(t, h); got != idBasalt {
			t.Errorf("%s: acquired %s, want %s, the member with vision", path, got, idBasalt)
		}
	}
}

func TestPoolRefusesAnImageWhenNoMemberHasVision(t *testing.T) {
	h := poolHarness("")
	cat := h.srv.deps.Catalog.Current()
	cat.Pools = cookbooktest.Pools(map[string][]string{"auto": {"coder-3d"}})
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp",
		`{"model":"auto","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "takes no images") {
		t.Fatalf("code %d body %s, want 400 naming images", rr.Code, rr.Body)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("Acquire called: %v", h.mgr.calls)
	}
}

// chatOf is a chat request to auto whose one message is n characters long.
func chatOf(n int) string {
	return fmt.Sprintf(`{"model":"auto","max_tokens":1024,"messages":[{"role":"user","content":%q}]}`, strings.Repeat("a", n))
}

func TestPoolSkipsAMemberWhoseContextIsTooSmall(t *testing.T) {
	h := poolHarness(idCoder)
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", chatOf(3*100_000)) // ~100k tokens: above coder's 64k
	if got := acquired(t, h); got != idBasalt {
		t.Fatalf("acquired %s, want %s (256k)", got, idBasalt)
	}
	if _, _, why := lastPool(t, h); why != poolFirst {
		t.Fatalf("reason %q, want first", why)
	}
}

func TestPoolSendsAPromptBeyondEveryContextToTheWidestMember(t *testing.T) {
	h := poolHarness(idCoder)
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", chatOf(3*300_000)) // ~300k tokens: above every member
	if got := acquired(t, h); got != idBasalt {
		t.Fatalf("acquired %s, want the widest %s", got, idBasalt)
	}
	if _, _, why := lastPool(t, h); why != poolContext {
		t.Fatalf("reason %q, want context", why)
	}
}

func TestPoolMovesOnFromAMemberThatCannotStart(t *testing.T) {
	h := poolHarness("")
	h.mgr.failFirst = []error{fmt.Errorf("start coder: %w", fit.ErrNotInstalled)}
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if len(h.mgr.calls) != 2 || !strings.HasPrefix(h.mgr.calls[1], idBasalt) {
		t.Fatalf("calls = %v, want coder then inkling", h.mgr.calls)
	}
	if r, _, _ := lastPool(t, h); r != idBasalt {
		t.Fatalf("recorded %s, want %s", r, idBasalt)
	}
}

func TestPoolDoesNotMoveOnWhenTheCardsAreHeld(t *testing.T) {
	h := poolHarness("")
	h.mgr.err = fmt.Errorf("start coder: %w", deploy.ErrHeld)
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if len(h.mgr.calls) != 1 || rr.Code != http.StatusConflict {
		t.Fatalf("calls = %v code %d, want one Acquire and 409", h.mgr.calls, rr.Code)
	}
}

func TestModelsListsAPoolOnlyWhereAMemberRuns(t *testing.T) {
	h := poolHarness("")
	rr := h.do("GET", "/v1/models", "Bearer key-omp", "")
	var got struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range got.Data {
		ids = append(ids, m.ID)
	}
	if want := []string{"auto", "coder-3d", "inkling"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v (away has no member on gpu-a)", ids, want)
	}
	rr = h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"away","messages":[]}`)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("away: code %d, want 404", rr.Code)
	}
}

func TestNeedsOfCountsTextHighAndLeavesImagesOut(t *testing.T) {
	body, err := decodeObject([]byte(`{"model":"m","max_tokens":100,"messages":[{"role":"user","content":[
		{"type":"text","text":"` + strings.Repeat("a", 3000) + `"},
		{"type":"image_url","image_url":{"url":"data:image/png;base64,` + strings.Repeat("A", 90000) + `"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	n := needsOf(body)
	if n.images != 1 {
		t.Fatal("image not seen")
	}
	// 3000 characters of text at 3 a token, the role and type strings, and the 100-token reply; the image adds none.
	if n.tokens < 1100 || n.tokens > 1110 {
		t.Fatalf("tokens = %d, want about 1100", n.tokens)
	}
}

// A Pool whose members do not fit on the Host's card passes over to the ones that do: Fit's check is advisory to
// the member choice, and the start path refuses the others with its own named cause.
func TestPoolPrefersAMemberWhoseCardStillHolds(t *testing.T) {
	h := poolHarness("")
	h.srv.deps.RecipeFit = func(r cookbook.Recipe) (bool, string) { return r.ID != idBasalt, "" }
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want %s", got, idCoder)
	}
	if r, p, why := lastPool(t, h); r != idCoder || p != "auto" || why != poolFirst {
		t.Fatalf("record = %s %s %s", r, p, why)
	}
}

// When Fit cannot say, every member stays and the Pool keeps its order: the start path refuses the first choice
// with the card cause, and the Pool moves on.
func TestPoolKeepsItsOrderWhenNothingFits(t *testing.T) {
	h := poolHarness("")
	h.srv.deps.RecipeFit = func(r cookbook.Recipe) (bool, string) { return false, "" }
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want %s", got, idCoder)
	}
}

func TestPoolRequestRecordsImagesAndTheRecipeThatHeldTheCard(t *testing.T) {
	h := poolHarness(idBasalt)
	body := `{"model":"auto","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"hi"},` +
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}},{"type":"image_url","image_url":{"url":"data:image/png;base64,BBBB"}}]}]}`
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", body)
	q := h.rec.reqs[len(h.rec.reqs)-1]
	if q.Images == nil || *q.Images != 2 || q.Held == nil || *q.Held != idBasalt {
		t.Fatalf("recorded images %v held %v, want 2 and %s", q.Images, q.Held, idBasalt)
	}
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	q = h.rec.reqs[len(h.rec.reqs)-1]
	if q.Images == nil || *q.Images != 0 {
		t.Fatalf("a request without images recorded %v, want 0", q.Images)
	}
}

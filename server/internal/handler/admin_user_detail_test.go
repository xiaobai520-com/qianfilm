package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
)

func TestAdminUserDetailReadOnly(t *testing.T) {
	gdb, _ := bonnieTestDatabase(t)
	service := auth.New(gdb, "fixture", time.Hour, 100, true, false)
	admin := model.User{ID: "admin-user", Username: "admin", DisplayName: "管理员", Phone: "13800000000"}
	target := model.User{ID: "target-user", Username: "target", DisplayName: "目标用户", Phone: "13900000000"}
	shared := model.User{ID: "a1b2c333-1234-4123-8123-111122223333", Username: "shared", DisplayName: "共享积分用户", Phone: "13700000000", BonnieWallet: true}
	shared.BonnieSub = &shared.ID
	if err := gdb.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&target).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&shared).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.SystemAdmin{UserID: admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.Project{ID: "project-1", OwnerID: target.ID, Title: "测试项目", Data: "{}", Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.Job{ID: "job-1", ProjectID: "project-1", OwnerID: target.ID, Kind: "video", Status: "completed", Input: "{}", IdempotencyKey: "job-1"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.GalleryWork{ID: "work-1", OwnerID: target.ID, Title: "公开作品", Video: "/media/a.mp4", Visibility: "public"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.Follow{FollowerID: target.ID, FolloweeID: admin.ID, CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&model.Follow{FollowerID: admin.ID, FolloweeID: target.ID, CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}

	handler := NewAdminHandler(gdb, service, nil)
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/products/v1/wallet/users/"+shared.ID+"/balance" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"balance":{"totalPoints":10100,"frozen":25}}`)
	}))
	defer iam.Close()
	handler.SetBonniePoints(bonnie.NewPointsClient(iam.URL, "fixture", "secret"))
	gin.SetMode(gin.TestMode)
	app := gin.New()
	app.Use(apperr.Recovery(), middleware.Auth(service))
	app.GET("/qianapi/admin/users/:id", handler.UserDetail)
	app.GET("/qianapi/admin/users/:id/jobs", handler.UserJobs)
	app.GET("/qianapi/admin/users/:id/projects", handler.UserProjects)
	app.GET("/qianapi/admin/users/:id/works", handler.UserWorks)
	app.GET("/qianapi/admin/users/:id/following", handler.UserFollowing)
	app.GET("/qianapi/admin/users/:id/followers", handler.UserFollowers)

	token, _, err := service.SignSession(&admin)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) map[string]any {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/qianapi/admin/users/"+target.ID+path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: got HTTP %d: %s", path, response.Code, response.Body)
		}
		var body map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}

	detail := get("")
	stats := detail["stats"].(map[string]any)
	if stats["projects"].(float64) != 1 || stats["jobs"].(float64) != 1 || stats["works"].(float64) != 1 ||
		stats["followers"].(float64) != 1 || stats["following"].(float64) != 1 {
		t.Fatalf("unexpected stats: %v", stats)
	}
	if detail["user"].(map[string]any)["username"] != target.Username {
		t.Fatalf("unexpected user payload: %v", detail["user"])
	}
	for _, list := range []string{"/jobs", "/projects", "/works", "/following", "/followers"} {
		body := get(list)
		if body["total"].(float64) != 1 || len(body["items"].([]any)) != 1 {
			t.Fatalf("%s: unexpected listing %v", list, body)
		}
	}

	sharedRequest := httptest.NewRequest(http.MethodGet, "/qianapi/admin/users/"+shared.ID, nil)
	sharedRequest.Header.Set("Authorization", "Bearer "+token)
	sharedResponse := httptest.NewRecorder()
	app.ServeHTTP(sharedResponse, sharedRequest)
	if sharedResponse.Code != http.StatusOK {
		t.Fatalf("shared detail: got HTTP %d: %s", sharedResponse.Code, sharedResponse.Body)
	}
	var sharedDetail map[string]any
	if err := json.Unmarshal(sharedResponse.Body.Bytes(), &sharedDetail); err != nil {
		t.Fatal(err)
	}
	sharedCredits := sharedDetail["credits"].(map[string]any)
	if sharedCredits["source"] != "bonnie" || sharedCredits["available"].(float64) != 10100 || sharedCredits["held"].(float64) != 25 {
		t.Fatalf("shared wallet balance was not read from Bonnie: %v", sharedCredits)
	}
}

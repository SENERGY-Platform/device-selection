/*
 * Copyright 2026 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SENERGY-Platform/device-selection/v2/pkg/configuration"
	"github.com/SENERGY-Platform/device-selection/v2/pkg/controller"
	"github.com/SENERGY-Platform/device-selection/v2/pkg/model"
)

// testToken is a parseable, unsigned test token; nothing in these tests verifies it
const testToken = `Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJleHAiOjEwMDAwMDAwMDAsImlhdCI6MTAwMDAwMDAwMCwiYXV0aF90aW1lIjoxMDAwMDAwMDAwLCJpc3MiOiJpbnRlcm5hbCIsImF1ZCI6W10sInN1YiI6InRlc3QiLCJ0eXAiOiJCZWFyZXIiLCJhenAiOiJmcm9udGVuZCIsInJlYWxtX2FjY2VzcyI6eyJyb2xlcyI6WyJhZG1pbiIsImRldmVsb3BlciIsInVzZXIiXX0sInJlc291cmNlX2FjY2VzcyI6eyJtYXN0ZXItcmVhbG0iOnsicm9sZXMiOltdfSwiQmFja2VuZC1yZWFsbSI6eyJyb2xlcyI6W119LCJhY2NvdW50Ijp7InJvbGVzIjpbXX19LCJyb2xlcyI6WyJhZG1pbiIsImRldmVsb3BlciIsInVzZXIiXSwibmFtZSI6IlNlcGwgQWRtaW4iLCJwcmVmZXJyZWRfdXNlcm5hbWUiOiJzZXBsIiwiZ2l2ZW5fbmFtZSI6IlNlcGwiLCJsb2NhbGUiOiJlbiIsImZhbWlseV9uYW1lIjoiQWRtaW4iLCJlbWFpbCI6InNlcGxAc2VwbC5kZSJ9.-A5JKZptW3UrvaK5vD06eVuzoa1snijdneUOjDCKt6w`

// importServices stands in for import-repository and import-deploy: one import instance of the
// type "type-1", whose full type import-repository answers with typeStatus and typeBody
func importServices(t *testing.T, typeStatus int, typeBody string) (repoUrl string, deployUrl string) {
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/import-types":
			w.Header().Set("X-Total-Count", "1")
			_, _ = w.Write([]byte(`[{"id":"type-1"}]`))
		case "/import-types/type-1":
			w.WriteHeader(typeStatus)
			_, _ = w.Write([]byte(typeBody))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(repo.Close)
	deploy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/instances" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[{"id":"import-1","import_type_id":"type-1"}]`))
	}))
	t.Cleanup(deploy.Close)
	return repo.URL, deploy.URL
}

func querySelectables(t *testing.T, repoUrl string, deployUrl string) *httptest.ResponseRecorder {
	config := &configuration.ConfigStruct{LogLevel: "error", ImportRepoUrl: repoUrl, ImportDeployUrl: deployUrl}
	ctrl, err := controller.New(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v2/query/selectables?include_imports=true", strings.NewReader(`[]`))
	request.Header.Set("Authorization", testToken)
	response := httptest.NewRecorder()
	GetRouterWithoutMiddleware(config, ctrl).ServeHTTP(response, request)
	return response
}

// SNRGY-4750: an import type the caller may not read used to come back as status 200 with the
// error text as body, which no client can decode
func TestQuerySelectablesKeepsTheStatusOfARejectedImportType(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			repoUrl, deployUrl := importServices(t, status, "forbidden")
			response := querySelectables(t, repoUrl, deployUrl)
			if response.Code != status {
				t.Fatalf("status %v, expected %v of import-repository: %v", response.Code, status, response.Body.String())
			}
			body := response.Body.String()
			if !strings.Contains(body, "type-1") || !strings.Contains(body, "import-repository") || !strings.Contains(body, "forbidden") {
				t.Errorf("the error names neither the import type, the service nor its answer: %v", body)
			}
		})
	}
}

func TestQuerySelectablesReadableImportType(t *testing.T) {
	repoUrl, deployUrl := importServices(t, http.StatusOK, `{"id":"type-1"}`)
	response := querySelectables(t, repoUrl, deployUrl)
	if response.Code != http.StatusOK {
		t.Fatalf("status %v: %v", response.Code, response.Body.String())
	}
	var result []model.Selectable
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Errorf("response is no selectables list: %v: %v", err, response.Body.String())
	}
}

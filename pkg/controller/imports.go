/*
 * Copyright 2020 InfAI (CC SES)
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

package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/SENERGY-Platform/device-selection/v2/pkg/model"
	"github.com/SENERGY-Platform/device-selection/v2/pkg/model/devicemodel"
	importrepo "github.com/SENERGY-Platform/import-repository/lib/client"
	"github.com/SENERGY-Platform/service-commons/pkg/jwt"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

func (this *Controller) getFilteredImports(ctx context.Context, token string, descriptions model.FilterCriteriaAndSet) (result []model.Selectable, err error, code int) {
	jwtToken, err := jwt.Parse(token)
	if err != nil {
		return result, err, http.StatusInternalServerError
	}

	criteria := getImportTypeCriteria(descriptions)

	importTypes, _, err, code := this.importrepo.ListImportTypes(jwtToken, importrepo.ImportTypeListOptions{
		Limit:                       1000,
		Offset:                      0,
		SortBy:                      "name.asc",
		Criteria:                    criteria,
		AndCombineCriteriaAspectIds: true,
	})
	if err != nil {
		return result, err, code
	}
	importTypeIds := []string{}
	for _, importType := range importTypes {
		importTypeIds = append(importTypeIds, importType.Id)
	}

	this.config.GetLogger().Debug("getFilteredImports()::Found "+strconv.Itoa(len(importTypeIds))+" matching import types", "importTypeIds", importTypeIds)

	instances, err, code := this.getImportsByTypes(ctx, token, importTypeIds)
	if err != nil {
		return result, err, code
	}
	this.config.GetLogger().Debug("getFilteredImports()::Found " + strconv.Itoa(len(instances)) + " matching import instances")

	for _, instance := range instances {
		temp := instance //prevent that every result element becomes the last element of groups
		for _, importType := range importTypes {
			if importType.Id == temp.ImportTypeId {
				tempType := importType //prevent that every result element points at the same type
				result = append(result, model.Selectable{Import: &temp, ImportType: &tempType})
			}
		}
	}
	return result, err, code
}

// getImportTypeCriteria renders filter criteria as import-type criteria. The queried aspects
// are passed on as they are and the request sets AndCombineCriteriaAspectIds: the
// import-repository then requires the same content variable to carry all of them and resolves
// the subtree each of them covers itself, which is the same reading the device-repository
// gives an aspect list.
func getImportTypeCriteria(descriptions model.FilterCriteriaAndSet) (result []importrepo.ImportTypeFilterCriteria) {
	for _, c := range descriptions {
		result = append(result, importrepo.ImportTypeFilterCriteria{
			FunctionId: c.FunctionId,
			AspectIds:  c.GetAspectIds(),
		})
	}
	return result
}

func (this *Controller) getFilteredImportsV2(ctx context.Context, token string, descriptions model.FilterCriteriaAndSet, importPathTrimFirstElement bool) (result []model.Selectable, err error, code int) {
	jwtToken, err := jwt.Parse(token)
	if err != nil {
		return result, err, http.StatusInternalServerError
	}
	criteria := getImportTypeCriteria(descriptions)
	importTypes, _, err, code := this.importrepo.ListImportTypes(jwtToken, importrepo.ImportTypeListOptions{
		Limit:                       1000,
		Offset:                      0,
		SortBy:                      "name.asc",
		Criteria:                    criteria,
		AndCombineCriteriaAspectIds: true,
	})
	if err != nil {
		return result, err, code
	}
	importTypeIds := []string{}
	for _, importType := range importTypes {
		importTypeIds = append(importTypeIds, importType.Id)
	}

	this.config.GetLogger().Debug("getFilteredImports()::Found "+strconv.Itoa(len(importTypeIds))+" matching import types", "importTypeIds", importTypeIds)

	instances, err, code := this.getImportsByTypes(ctx, token, importTypeIds)
	if err != nil {
		return result, err, code
	}
	this.config.GetLogger().Debug("getFilteredImports()::Found " + strconv.Itoa(len(instances)) + " matching import instances")

	aspectCache := &map[string]devicemodel.AspectNode{}

	for _, instance := range instances {
		temp := instance //prevent that every result element becomes the last element of groups
		if temp.ImportTypeId != "" {
			//code still holds the 200 of getImportsByTypes; every error below has to name its own status
			fullType, err, typeCode := this.getFullImportType(ctx, token, temp.ImportTypeId)
			if err != nil {
				return result, err, typeCode
			}
			var pathOptions []model.PathOption
			if importPathTrimFirstElement {
				for _, sub := range fullType.Output.SubContentVariables {
					subOptions, err := this.getImportPathOptions(ctx, token, sub, descriptions, nil, aspectCache)
					if err != nil {
						return result, err, http.StatusInternalServerError
					}
					pathOptions = append(pathOptions, subOptions...)
				}
			} else {
				pathOptions, err = this.getImportPathOptions(ctx, token, fullType.Output, descriptions, nil, aspectCache)
				if err != nil {
					return result, err, http.StatusInternalServerError
				}
			}

			var pathOptionsMap map[string][]model.PathOption
			if pathOptions != nil && len(pathOptions) > 0 {
				pathOptionsMap = map[string][]model.PathOption{fullType.Id: pathOptions}
				result = append(result, model.Selectable{Import: &temp, ImportType: &fullType, ServicePathOptions: pathOptionsMap})
			}
		}
	}
	return result, nil, http.StatusOK
}

func (this *Controller) getImportPathOptions(ctx context.Context, token string, variable model.ImportContentVariable, criteria model.FilterCriteriaAndSet, currentPath []string, aspectCache *map[string]devicemodel.AspectNode) (result []model.PathOption, err error) {
	currentPath = append(currentPath, variable.Name)
	descriptor := model.ImportVariable(&variable)
	match, err := this.contentVariableContainsAnyCriteria(ctx, descriptor, criteria, token, aspectCache)
	//match, err := this.importVariableMatchesAllCriteria(ctx, token, variable, criteria, aspectCache)
	if err != nil {
		return result, err
	}
	if match {
		//the aspects of an import content variable are answered as the bare nodes they name;
		//unlike a device path option this one never resolved the hierarchy
		var aspectNodes []devicemodel.AspectNode
		for _, aspectId := range slices.Sorted(slices.Values(descriptor.GetAspectIds())) {
			aspectNodes = append(aspectNodes, devicemodel.AspectNode{Id: aspectId})
		}
		aspectNode := devicemodel.AspectNode{}
		if len(aspectNodes) > 0 {
			aspectNode = aspectNodes[0] //deprecated alias: the alphabetically first
		}
		result = append(result, model.PathOption{
			Path:             strings.Join(currentPath, "."),
			CharacteristicId: variable.CharacteristicId,
			AspectNode:       aspectNode,
			AspectNodes:      aspectNodes,
			FunctionId:       variable.FunctionId,
			IsVoid:           false,
			Type:             variable.Type,
			Interaction:      devicemodel.EVENT,
		})
	}
	for _, sub := range variable.SubContentVariables {
		temp, err := this.getImportPathOptions(ctx, token, sub, criteria, currentPath, aspectCache)
		if err != nil {
			return result, err
		}
		result = append(result, temp...)
	}
	return result, nil
}

func (this *Controller) importVariableMatchesAllCriteria(ctx context.Context, token string, variable model.ImportContentVariable, criteria []devicemodel.FilterCriteria, cache *map[string]devicemodel.AspectNode) (match bool, err error) {
	for _, c := range criteria {
		match, err = this.contentVariableContainsCriteria(ctx, model.ImportVariable(&variable), c, token, cache)
		if err != nil {
			return false, err
		}
		if match {
			return true, nil
		}
	}
	return false, nil
}

func (this *Controller) getImportsByTypes(ctx context.Context, token string, typeIds []string) (result []model.Import, err error, code int) {
	req, err := http.NewRequestWithContext(ctx, "GET", this.config.ImportDeployUrl+"/instances?&limit=10000&offset=0&sort=name.asc", nil)
	if err != nil {
		debug.PrintStack()
		return result, err, http.StatusInternalServerError
	}
	req.Header.Set("Authorization", token)
	otel.GetTextMapPropagator().Inject(req.Context(), propagation.HeaderCarrier(req.Header))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		debug.PrintStack()
		return result, err, http.StatusInternalServerError
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		buf := new(bytes.Buffer)
		buf.ReadFrom(resp.Body)
		debug.PrintStack()
		return result, errors.New(buf.String()), resp.StatusCode
	}
	all := []model.Import{}
	err = json.NewDecoder(resp.Body).Decode(&all)
	if err != nil {
		debug.PrintStack()
		return result, err, http.StatusInternalServerError
	}

	for _, instance := range all {
		for _, typeId := range typeIds {
			if typeId == instance.ImportTypeId {
				result = append(result, instance)
				break
			}
		}
	}

	return result, nil, http.StatusOK
}

// getFullImportType reads an import type from import-repository. A rejection by import-repository
// keeps its status, so that a caller can tell a missing permission on the type from a failure.
func (this *Controller) getFullImportType(ctx context.Context, token string, id string) (fullType model.ImportType, err error, code int) {
	code = http.StatusOK
	err = this.cache.Use(id, func() (interface{}, error) {
		var result model.ImportType
		req, err := http.NewRequestWithContext(ctx, "GET", this.config.ImportRepoUrl+"/import-types/"+id, nil)
		if err != nil {
			debug.PrintStack()
			return result, err
		}
		req.Header.Set("Authorization", token)
		otel.GetTextMapPropagator().Inject(req.Context(), propagation.HeaderCarrier(req.Header))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			debug.PrintStack()
			return result, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			buf := new(bytes.Buffer)
			buf.ReadFrom(resp.Body)
			debug.PrintStack()
			code = resp.StatusCode
			return result, fmt.Errorf("import type %v: import-repository answered %v: %v", id, resp.StatusCode, strings.TrimSpace(buf.String()))
		}

		err = json.NewDecoder(resp.Body).Decode(&result)
		if err != nil {
			debug.PrintStack()
			return result, err
		}

		return result, nil
	}, &fullType)
	if err != nil && code < 300 {
		code = http.StatusInternalServerError
	}
	return
}

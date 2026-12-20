package docker

import (
	"net/http"

	"github.com/gin-gonic/gin"

	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/router/respond"
)

func (r *handlers) handleRegistriesList(c *gin.Context) {
	registries, err := r.app.RegistryService.ListRegistries()
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, registries)
}

func (r *handlers) handleRegistriesCreate(c *gin.Context) {
	var reqBody struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		PreviousURL string `json:"previous_url"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	err := r.app.RegistryService.SaveRegistry(&filerepo.RegistryRecord{
		Name:     reqBody.Name,
		URL:      reqBody.URL,
		Username: reqBody.Username,
		Password: reqBody.Password,
	}, reqBody.PreviousURL)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleRegistriesRemove(c *gin.Context) {
	var reqBody struct {
		URL string `json:"url"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	err := r.app.RegistryService.DeleteRegistry(reqBody.URL)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleRegistriesTest(c *gin.Context) {
	var reqBody struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	success, msg := r.app.RegistryService.TestRegistry(reqBody.URL, reqBody.Username, reqBody.Password)
	c.JSON(http.StatusOK, gin.H{"success": success, "message": msg})
}

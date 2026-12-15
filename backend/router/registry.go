package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"rabbit-panel/repository"
)

func (r *Router) handleRegistriesList(c *gin.Context) {
	registries, err := r.app.RegistryService.ListRegistries()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, registries)
}

func (r *Router) handleRegistriesCreate(c *gin.Context) {
	var reqBody struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		PreviousURL string `json:"previous_url"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.RegistryService.SaveRegistry(&repository.RegistryRecord{
		Name:     reqBody.Name,
		URL:      reqBody.URL,
		Username: reqBody.Username,
		Password: reqBody.Password,
	}, reqBody.PreviousURL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleRegistriesRemove(c *gin.Context) {
	var reqBody struct {
		URL string `json:"url"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.RegistryService.DeleteRegistry(reqBody.URL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleRegistriesTest(c *gin.Context) {
	var reqBody struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	success, msg := r.app.RegistryService.TestRegistry(reqBody.URL, reqBody.Username, reqBody.Password)
	c.JSON(http.StatusOK, gin.H{"success": success, "message": msg})
}

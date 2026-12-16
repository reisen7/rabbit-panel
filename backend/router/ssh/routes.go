package ssh

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
)

type handlers struct{ app *config.App }

func Register(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/ssh/credentials", r.handleSshCredentialsList)
	api.POST("/ssh/credentials", r.handleSshCredentialCreate)
	api.DELETE("/ssh/credentials", r.handleSshCredentialDelete)
	api.GET("/ssh/known-hosts", r.handleSshKnownHostsList)
	api.DELETE("/ssh/known-hosts", r.handleSshKnownHostDelete)
	api.GET("/ssh/terminal", r.handleSshTerminalWS)
	api.POST("/ssh/sftp/list", r.handleSshSftpList)
	api.POST("/ssh/sftp/read", r.handleSshSftpRead)
	api.POST("/ssh/sftp/write", r.handleSshSftpWrite)
	api.POST("/ssh/sftp/mkdir", r.handleSshSftpMkdir)
	api.POST("/ssh/sftp/delete", r.handleSshSftpDelete)
	api.POST("/ssh/sftp/rename", r.handleSshSftpRename)
	api.POST("/ssh/sftp/download", r.handleSshSftpDownload)
	api.POST("/ssh/sftp/upload", r.handleSshSftpUpload)
}

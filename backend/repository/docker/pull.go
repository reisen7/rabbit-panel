package docker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type pullMessage struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Progress    string `json:"progress"`
	Error       string `json:"error"`
	ErrorDetail *struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
}

// ConsumeImagePull 接管并关闭 Docker 返回的流。HTTP 200 之后仍可能收到层下载错误。
func ConsumeImagePull(body io.ReadCloser, progress func(string)) error {
	defer body.Close()
	decoder := json.NewDecoder(body)
	complete := false
	for {
		var msg pullMessage
		err := decoder.Decode(&msg)
		if err == io.EOF {
			if !complete {
				return errors.New("镜像拉取结束，但未收到完成状态")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取镜像拉取进度: %w", err)
		}
		if msg.ErrorDetail != nil && msg.ErrorDetail.Message != "" {
			return errors.New(msg.ErrorDetail.Message)
		}
		if msg.Error != "" {
			return errors.New(msg.Error)
		}
		if msg.ErrorDetail != nil {
			return errors.New("镜像拉取失败，Docker 未返回错误详情")
		}

		// Docker 的分层 Pull complete 不代表整张镜像已完成；继续读到 EOF，保留后续错误。
		if msg.ID == "" && strings.HasPrefix(msg.Status, "Status: ") {
			complete = true
		}
		if progress != nil && msg.Status != "" {
			if msg.Progress != "" {
				progress(fmt.Sprintf("%s: %s %s", msg.ID, msg.Status, msg.Progress))
			} else {
				progress(msg.Status)
			}
		}
	}
}

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/docker/docker/api/types"
)

var ErrPullUnconfirmed = errors.New("镜像拉取结果未确认")

var imageDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type PullRequest struct {
	Name     string
	Options  types.ImagePullOptions
	Progress func(string)
}

type pullMessage struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Progress string `json:"progress"`
	Aux      struct {
		Digest string `json:"Digest"`
	} `json:"aux"`
	Error       string `json:"error"`
	ErrorDetail *struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
}

// PullImage 读完整个响应后才确认结果，Docker 可能在 HTTP 200 和完成提示后才报告错误。
func PullImage(ctx context.Context, repo Repository, req PullRequest) error {
	body, err := repo.ImagePull(ctx, req.Name, req.Options)
	if err != nil {
		return err
	}
	result, err := readPullStream(body, req.Progress)
	if err != nil {
		return err
	}
	if result.complete {
		return nil
	}
	if !imageDigestPattern.MatchString(result.digest) {
		return ErrPullUnconfirmed
	}

	// 只有摘要时，以请求的引用核对本地镜像，不能仅凭同名旧镜像存在判定成功。
	info, _, err := repo.ImageInspectWithRaw(ctx, req.Name)
	if err != nil {
		return fmt.Errorf("%w: 核对镜像摘要: %w", ErrPullUnconfirmed, err)
	}
	for _, ref := range info.RepoDigests {
		if strings.HasSuffix(ref, "@"+result.digest) {
			return nil
		}
	}
	return fmt.Errorf("%w: 本地镜像摘要不匹配", ErrPullUnconfirmed)
}

type pullResult struct {
	complete bool
	digest   string
}

func readPullStream(body io.ReadCloser, progress func(string)) (pullResult, error) {
	defer body.Close()
	decoder := json.NewDecoder(body)
	var result pullResult
	for {
		var msg pullMessage
		err := decoder.Decode(&msg)
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			return result, fmt.Errorf("%w: 读取镜像拉取进度: %w", ErrPullUnconfirmed, err)
		}
		if msg.ErrorDetail != nil && msg.ErrorDetail.Message != "" {
			return result, errors.New(msg.ErrorDetail.Message)
		}
		if msg.Error != "" {
			return result, errors.New(msg.Error)
		}
		if msg.ErrorDetail != nil {
			return result, errors.New("镜像拉取失败，Docker 未返回错误详情")
		}

		if msg.ID == "" {
			result.observeImageStatus(msg)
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

// 只识别整张镜像的完成文案；分层 Pull complete 及任意 Status 字段都不足以确认成功。
func (r *pullResult) observeImageStatus(msg pullMessage) {
	for _, prefix := range []string{"Status: Downloaded newer image for ", "Status: Image is up to date for "} {
		if name, ok := strings.CutPrefix(msg.Status, prefix); ok && strings.TrimSpace(name) != "" {
			r.complete = true
			return
		}
	}
	if digest, ok := strings.CutPrefix(msg.Status, "Digest: "); ok {
		r.digest = strings.TrimSpace(digest)
	} else if msg.Aux.Digest != "" {
		r.digest = msg.Aux.Digest
	}
}

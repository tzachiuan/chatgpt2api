package handler

import (
	"net/http"
	"strings"

	"github.com/basketikun/chatgpt2api/internal/service"
	"github.com/gin-gonic/gin"
)

// EmailImportHandler 暴露邮箱批量导入与待授权暂存接口（均在 Admin 中间件后）。
type EmailImportHandler struct {
	service *service.EmailImportService
}

func NewEmailImportHandler(emailImportService *service.EmailImportService) *EmailImportHandler {
	return &EmailImportHandler{service: emailImportService}
}

func (h *EmailImportHandler) RegisterRoutes(router *gin.RouterGroup) {
	router.POST("/accounts/import-email", h.importEmail)
	router.POST("/accounts/import-email/stage", h.stage)
	router.GET("/accounts/pending", h.pending)
	router.POST("/accounts/pending/authorize", h.authorize)
	router.DELETE("/accounts/pending/:id", h.deletePending)
}

type emailImportRequest struct {
	Text              string `json:"text"`
	StopAfterFailures int    `json:"stop_after_failures"`
}

func (h *EmailImportHandler) importEmail(c *gin.Context) {
	var body emailImportRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		writeError(c, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeError(c, http.StatusBadRequest, errText("导入内容为空"))
		return
	}
	result, err := h.service.Import(c.Request.Context(), body.Text, body.StopAfterFailures)
	if err != nil && service.IsImportInputError(err) {
		writeError(c, http.StatusBadRequest, err)
		return
	}
	writeResult(c, result, err)
}

func (h *EmailImportHandler) stage(c *gin.Context) {
	var body emailImportRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		writeError(c, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeError(c, http.StatusBadRequest, errText("导入内容为空"))
		return
	}
	result, err := h.service.Stage(body.Text)
	if err != nil && service.IsImportInputError(err) {
		writeError(c, http.StatusBadRequest, err)
		return
	}
	writeResult(c, result, err)
}

func (h *EmailImportHandler) pending(c *gin.Context) {
	result, err := h.service.Pending()
	writeResult(c, result, err)
}

type authorizeRequest struct {
	ID  string `json:"id"`
	All bool   `json:"all"`
}

func (h *EmailImportHandler) authorize(c *gin.Context) {
	var body authorizeRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		writeError(c, http.StatusBadRequest, err)
		return
	}
	result, err := h.service.Authorize(c.Request.Context(), body.ID, body.All)
	writeResult(c, result, err)
}

func (h *EmailImportHandler) deletePending(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		writeError(c, http.StatusBadRequest, errText("缺少待授权账号 ID"))
		return
	}
	removed, err := h.service.Vault().Delete(id)
	if err != nil {
		writeError(c, http.StatusInternalServerError, err)
		return
	}
	count, _ := h.service.Vault().Count()
	c.JSON(http.StatusOK, gin.H{"removed": removed, "count": count})
}

type basicError string

func (e basicError) Error() string { return string(e) }

func errText(message string) error { return basicError(message) }

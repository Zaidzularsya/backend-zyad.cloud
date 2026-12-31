package handler

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/talent/dto"
)

func (h *Handler) GetTaskResponses(c *gin.Context) {
	res, err := h.svc.GetTaskResponses(c.Request.Context(), c.Param("taskId"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "respons tugas", res)
}

func (h *Handler) ExportTaskResponsesCSV(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	data, err := h.svc.ExportTaskResponsesCSV(c.Request.Context(), c.Param("taskId"), auditFromGin(c, user.ID))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	filename := fmt.Sprintf("talent-responses-%s.csv", time.Now().UTC().Format("20060102-150405"))
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/csv; charset=utf-8", data)
}

func (h *Handler) ReviewTaskSubmission(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.ReviewSubmissionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.ReviewTaskSubmission(c.Request.Context(), c.Param("submissionId"), req, auditFromGin(c, user.ID))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "penilaian tersimpan", res)
}

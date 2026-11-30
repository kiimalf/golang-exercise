package service

import (
	"errors"
	"latihan-fiber/app/model"
	"latihan-fiber/app/repository"
	"latihan-fiber/helper"
	"strings"

	"github.com/gofiber/fiber/v2"
)

type ReviewService struct {
	reviews repository.ReviewRepository
	courses repository.CourseRepository
	perms   *helper.PermissionSet
}

func NewReviewService(
	reviews repository.ReviewRepository,
	courses repository.CourseRepository,
	perms *helper.PermissionSet,
) *ReviewService {
	return &ReviewService{reviews: reviews, courses: courses, perms: perms}
}

// Create godoc
//
// @Summary Menulis ulasan untuk sebuah kelas
// @Description Hanya peserta kelas. Satu mahasiswa hanya boleh menulis satu ulasan per kelas.
// @Tags reviews
// @Accept json
// @Produce json
// @Param id path int true "ID kelas"
// @Param body body model.CreateReviewRequest true "Isi ulasan"
// @Success 201 {object} model.WebResponse{data=model.Review}
// @Failure 403 {object} model.ErrorResponse "NOT_ENROLLED"
// @Failure 409 {object} model.ErrorResponse "ALREADY_REVIEWED"
// @Failure 422 {object} model.ErrorResponse
// @Security BearerAuth
// @Router /courses/{id}/reviews [post]
func (s *ReviewService) Create(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	current, ok := helper.CurrentUser(c)
	if !ok {
		return helper.Unauthorized("Belum terautentikasi")
	}
	courseID, valid := helper.ParamId(c)
	if !valid {
		return helper.BadRequest("ID harus berupa angka positif")
	}

	var req model.CreateReviewRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.BadRequest("Body harus berupa JSON yang valid")
	}
	req.Comment = strings.TrimSpace(req.Comment)
	req.Tags = NormalizeTags(req.Tags)
	if errs := helper.ValidateStruct(req); errs != nil {
		return helper.Validation(errs)
	}

	if _, err := s.courses.FindByID(ctx, courseID); err != nil {
		return translateReviewError(err)
	}
	enrolled, err := s.courses.IsEnrolled(ctx, courseID, current.UserID)
	if err != nil {
		return helper.Internal(err)
	}
	if !enrolled {
		return helper.NewError(fiber.StatusForbidden, "NOT_ENROLLED",
			"Hanya peserta kelas yang boleh menulis ulasan")
	}

	created, err := s.reviews.Create(ctx, model.Review{
		CourseID: courseID, UserID: current.UserID, Username: current.Username,
		Rating: req.Rating, Comment: req.Comment, Tags: req.Tags,
	})
	if err != nil {
		return translateReviewError(err)
	}
	return helper.Created(c, "Ulasan berhasil disimpan", created,
		"/api/v1/reviews/"+created.ID)
}

// ListByCourse godoc
//
// @Summary Daftar ulasan sebuah kelas, terbaru lebih dulu
// @Description Cursor pagination: kirim meta.next_before sebagai parameter before untuk halaman berikutnya.
// @Tags reviews
// @Produce json
// @Param id path int true "ID kelas"
// @Param tag query string false "Saring berdasarkan tag"
// @Param before query string false "Cursor: id ulasan terakhir yang sudah dilihat"
// @Param limit query int false "Jumlah per halaman, 1 sampai 50" default(10)
// @Success 200 {object} model.ReviewPage
// @Failure 400 {object} model.ErrorResponse
// @Security BearerAuth
// @Router /courses/{id}/reviews [get]
func (s *ReviewService) ListByCourse(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	courseID, valid := helper.ParamId(c)
	if !valid {
		return helper.BadRequest("ID harus berupa angka positif")
	}

	q := model.ReviewQuery{
		CourseID: courseID,
		Tag:      strings.ToLower(strings.TrimSpace(c.Query("tag"))),
		Before:   c.Query("before"),
		Limit:    c.QueryInt("limit", 10),
	}
	if q.Limit < 1 || q.Limit > 50 {
		q.Limit = 10
	}

	want := q.Limit
	q.Limit = want + 1
	reviews, err := s.reviews.FindByCourse(ctx, q)
	if err != nil {
		return translateReviewError(err)
	}

	hasMore := len(reviews) > want
	if hasMore {
		reviews = reviews[:want]
	}
	next := ""
	if hasMore {
		next = reviews[len(reviews)-1].ID
	}

	return c.JSON(model.ReviewPage{
		Success: true,
		Message: "Daftar ulasan berhasil diambil",
		Data:    reviews,
		Meta:    model.ReviewPageMeta{Limit: want, HasMore: hasMore, NextBefore: next},
	})
}

// Summary godoc
//
// @Summary Ringkasan ulasan kelas (agregasi MongoDB)
// @Tags reviews
// @Produce json
// @Param id path int true "ID Kelas"
// @Success 200 {object} model.WebResponse{data=model.ReviewSummary}
// @Failure 400 {object} model.ErrorResponse
// @Failure 401 {object} model.ErrorResponse
// @Failure 404 {object} model.ErrorResponse
// @Security BearerAuth
// @Router /courses/{id}/reviews/summary [get]
func (s *ReviewService) Summary(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	courseID, valid := helper.ParamId(c)
	if !valid {
		return helper.BadRequest("ID harus berupa angka positif")
	}
	if _, err := s.courses.FindByID(ctx, courseID); err != nil {
		return translateCourseError(err)
	}

	summary, err := s.reviews.Summary(ctx, courseID)
	if err != nil {
		return helper.Internal(err)
	}
	return helper.Success(c, fiber.StatusOK, "Ringkasan ulasan berhasil diambil", summary)
}

// Get godoc
//
// @Summary Detail satu ulasan
// @Tags reviews
// @Produce json
// @Param id path string true "ID Ulasan (MongoDB ObjectID Hex)"
// @Success 200 {object} model.WebResponse{data=model.Review}
// @Failure 400 {object} model.ErrorResponse "ID ulasan tidak valid"
// @Failure 401 {object} model.ErrorResponse
// @Failure 404 {object} model.ErrorResponse
// @Security BearerAuth
// @Router /reviews/{id} [get]
func (s *ReviewService) Get(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	review, err := s.reviews.FindByID(ctx, c.Params("id"))
	if err != nil {
		return translateReviewError(err)
	}
	return helper.Success(c, fiber.StatusOK, "Ulasan ditemukan", review)
}

// Update godoc
//
// @Summary Mengubah ulasan milik sendiri
// @Tags reviews
// @Accept json
// @Produce json
// @Param id path string true "ID Ulasan"
// @Param body body model.UpdateReviewRequest true "Data ulasan yang diubah"
// @Success 200 {object} model.WebResponse{data=model.Review}
// @Failure 400 {object} model.ErrorResponse
// @Failure 401 {object} model.ErrorResponse
// @Failure 403 {object} model.ErrorResponse "Bukan pemilik ulasan"
// @Failure 404 {object} model.ErrorResponse
// @Failure 422 {object} model.ErrorResponse
// @Security BearerAuth
// @Router /reviews/{id} [patch]
func (s *ReviewService) Update(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	current, ok := helper.CurrentUser(c)
	if !ok {
		return helper.Unauthorized("Belum terautentikasi")
	}

	var req model.UpdateReviewRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.BadRequest("Body harus berupa JSON yang valid")
	}
	if req.Rating == nil && req.Comment == nil && req.Tags == nil {
		return helper.BadRequest("Tidak ada field yang diubah")
	}
	if req.Comment != nil {
		trimmed := strings.TrimSpace(*req.Comment)
		req.Comment = &trimmed
	}
	if req.Tags != nil {
		normalized := NormalizeTags(*req.Tags)
		req.Tags = &normalized
	}
	if errs := helper.ValidateStruct(req); errs != nil {
		return helper.Validation(errs)
	}

	updated, err := s.reviews.UpdateOwn(ctx, c.Params("id"), current.UserID, req)
	if err != nil {
		return translateReviewError(err)
	}
	return helper.Success(c, fiber.StatusOK, "Ulasan berhasil diubah", updated)
}

// Delete godoc
//
// @Summary Menghapus ulasan
// @Description Pemilik ulasan atau pengguna dengan permission review:moderate.
// @Tags reviews
// @Param id path string true "ID Ulasan"
// @Success 204 "Berhasil dihapus; tanpa body"
// @Failure 400 {object} model.ErrorResponse
// @Failure 401 {object} model.ErrorResponse
// @Failure 403 {object} model.ErrorResponse "Bukan pemilik ulasan dan tidak berhak moderasi"
// @Failure 404 {object} model.ErrorResponse
// @Security BearerAuth
// @Router /reviews/{id} [delete]
func (s *ReviewService) Delete(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	current, ok := helper.CurrentUser(c)
	if !ok {
		return helper.Unauthorized("Belum terautentikasi")
	}

	anyOwner := s.perms.Can(current.Role, "review:moderate")
	if err := s.reviews.Delete(ctx, c.Params("id"), current.UserID, anyOwner); err != nil {
		return translateReviewError(err)
	}
	return helper.NoContent(c)
}

// Reply godoc
//
// @Summary Membalas ulasan
// @Tags reviews
// @Accept json
// @Produce json
// @Param id path string true "ID Ulasan"
// @Param body body model.ReplyRequest true "Isi balasan ulasan"
// @Success 201 {object} model.WebResponse{data=model.Review}
// @Failure 400 {object} model.ErrorResponse
// @Failure 401 {object} model.ErrorResponse
// @Failure 404 {object} model.ErrorResponse
// @Failure 409 {object} model.ErrorResponse "REPLY_LIMIT: batas 50 balasan tercapai"
// @Failure 422 {object} model.ErrorResponse
// @Security BearerAuth
// @Router /reviews/{id}/replies [post]
func (s *ReviewService) Reply(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	current, ok := helper.CurrentUser(c)
	if !ok {
		return helper.Unauthorized("Belum terautentikasi")
	}

	var req model.ReplyRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.BadRequest("Body harus berupa JSON yang valid")
	}
	req.Body = strings.TrimSpace(req.Body)
	if errs := helper.ValidateStruct(req); errs != nil {
		return helper.Validation(errs)
	}

	updated, err := s.reviews.AddReply(ctx, c.Params("id"), model.Reply{
		UserID: current.UserID, Username: current.Username, Body: req.Body,
	})
	if err != nil {
		return translateReviewError(err)
	}
	return helper.Success(c, fiber.StatusCreated, "Balasan berhasil ditambahkan", updated)
}

// MarkHelpful godoc
//
// @Summary Menandai ulasan bermanfaat
// @Description Satu user hanya boleh menilai satu kali, dan tidak boleh menilai ulasan sendiri.
// @Tags reviews
// @Produce json
// @Param id path string true "ID Ulasan"
// @Success 200 {object} model.WebResponse{data=model.Review}
// @Failure 400 {object} model.ErrorResponse
// @Failure 401 {object} model.ErrorResponse
// @Failure 404 {object} model.ErrorResponse
// @Failure 409 {object} model.ErrorResponse "OWN_REVIEW atau ALREADY_VOTED"
// @Security BearerAuth
// @Router /reviews/{id}/helpful [post]
func (s *ReviewService) MarkHelpful(c *fiber.Ctx) error {
	ctx, cancel := helper.RequestContext(c)
	defer cancel()

	current, ok := helper.CurrentUser(c)
	if !ok {
		return helper.Unauthorized("Belum terautentikasi")
	}

	updated, err := s.reviews.MarkHelpful(ctx, c.Params("id"), current.UserID)
	if err != nil {
		return translateReviewError(err)
	}
	return helper.Success(c, fiber.StatusOK, "Terima kasih atas penilaiannya", updated)
}

func translateReviewError(err error) error {
	switch {
	case errors.Is(err, repository.ErrInvalidID):
		return helper.BadRequest("ID ulasan tidak valid")
	case errors.Is(err, repository.ErrNotFound):
		return helper.NotFound("Data tidak ditemukan")
	case errors.Is(err, repository.ErrDuplicate):
		return helper.NewError(fiber.StatusConflict, "ALREADY_REVIEWED",
			"Anda sudah menulis ulasan untuk kelas ini, ubah ulasan yang ada")
	case errors.Is(err, repository.ErrNotOwner):
		return helper.Forbidden("Hanya pemilik ulasan yang boleh melakukan ini")
	case errors.Is(err, repository.ErrOwnReview):
		return helper.NewError(fiber.StatusConflict, "OWN_REVIEW",
			"Tidak dapat menilai ulasan sendiri")
	case errors.Is(err, repository.ErrAlreadyVoted):
		return helper.NewError(fiber.StatusConflict, "ALREADY_VOTED",
			"Anda sudah menilai ulasan ini")
	case errors.Is(err, repository.ErrReplyLimit):
		return helper.NewError(fiber.StatusConflict, "REPLY_LIMIT",
			"Jumlah balasan sudah mencapai batas")
	default:
		return helper.Internal(err)
	}
}

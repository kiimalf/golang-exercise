//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"latihan-fiber/app/model"
	"latihan-fiber/app/repository"
	"latihan-fiber/app/service"
	"latihan-fiber/config"
	"latihan-fiber/helper"
	"latihan-fiber/route"
)

type api struct {
	app *fiber.App
	jwt *helper.JWTManager
}

func newAPI(t *testing.T) api {
	t.Helper()

	raw, err := repository.NewRoleRepository(pool).LoadPermissions(context.Background())
	if err != nil {
		t.Fatalf("memuat permission: %v", err)
	}
	perms := helper.NewPermissionSet(raw)
	jwtManager := helper.NewJWTManager("secret-khusus-test-minimal-32-karakter", "test", time.Minute)

	courseService := service.NewCourseService(
		repository.NewCourseRepository(pool),
		repository.NewOutboxRepository(pool),
		repository.NewTxManager(pool),
	)

	app := config.NewApp(slog.New(slog.NewTextHandler(io.Discard, nil)), route.Dependencies{
		Pool:          pool,
		JWT:           jwtManager,
		Permissions:   perms,
		CourseService: courseService,
	})
	return api{app: app, jwt: jwtManager}
}

func (a api) enroll(t *testing.T, student model.User, courseID int) (int, string) {
	t.Helper()

	token, err := a.jwt.GenerateAccess(student)
	if err != nil {
		t.Errorf("membuat token: %v", err)
		return 0, ""
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/courses/"+strconv.Itoa(courseID)+"/enroll", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.app.Test(req, -1)
	if err != nil {
		t.Errorf("request enroll: %v", err)
		return 0, ""
	}
	defer resp.Body.Close()

	var body struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body.Code
}

func (a api) swap(t *testing.T, student model.User, fromID, toID int) (int, string) {
	t.Helper()

	token, err := a.jwt.GenerateAccess(student)
	if err != nil {
		t.Errorf("membuat token swap: %v", err)
		return 0, ""
	}

	body := fmt.Sprintf(`{"from_course_id": %d, "to_course_id": %d}`, fromID, toID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/enrollments/swap", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.app.Test(req, -1)
	if err != nil {
		t.Errorf("request swap: %v", err)
		return 0, ""
	}
	defer resp.Body.Close()

	var res struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res)
	return resp.StatusCode, res.Code
}

func countRows(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int

	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return n
}

func (a api) drop(t *testing.T, student model.User, courseID int) int {
	t.Helper()

	token, err := a.jwt.GenerateAccess(student)
	if err != nil {
		t.Errorf("membuat token drop: %v", err)
		return 0
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/courses/"+strconv.Itoa(courseID)+"/enroll", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.app.Test(req, -1)
	if err != nil {
		t.Errorf("request drop: %v", err)
		return 0
	}
	defer resp.Body.Close()

	return resp.StatusCode
}

func TestEnrollEndpoint_WritesOutboxOnlyOnSuccess(t *testing.T) {
	a := newAPI(t)
	course := seedCourse(t, 3, 40)
	student := seedStudent(t)

	if status, _ := a.enroll(t, student, course.ID); status != http.StatusCreated {
		t.Fatalf("pendaftaran pertama: status = %d, seharusnya 201", status)
	}

	if status, code := a.enroll(t, student, course.ID); status != http.StatusConflict || code != "ALREADY_ENROLLED" {
		t.Fatalf("pendaftaran kedua: dapat %d %s, seharusnya 409 ALREADY_ENROLLED", status, code)
	}

	events := countRows(t,
		`SELECT COUNT(*) FROM outbox WHERE (payload->>'user_id')::INT = $1 AND event_type = $2`,
		student.ID, model.EventEnrollmentCreated)
	if events != 1 {
		t.Errorf("event enrollment.created = %d, seharusnya 1", events)
	}
}

func TestEnrollEndpoint_ConcurrentCreditLimit(t *testing.T) {
	a := newAPI(t)
	student := seedStudent(t)

	const attempts = 10
	courses := make([]model.Course, attempts)
	for i := range courses {
		courses[i] = seedCourse(t, 3, 40)
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results = map[int]int{}
		start   = make(chan struct{})
	)

	for _, c := range courses {
		wg.Add(1)
		go func(courseID int) {
			defer wg.Done()
			<-start
			status, _ := a.enroll(t, student, courseID)
			mu.Lock()
			results[status]++
			mu.Unlock()
		}(c.ID)
	}

	close(start)
	wg.Wait()

	maxCourses := service.MaxCreditsPerSemester / 3
	if results[http.StatusCreated] != maxCourses {
		t.Errorf("berhasil = %d, seharusnya %d (hasil lengkap: %v)", results[http.StatusCreated], maxCourses, results)
	}

	enrolled := countRows(t, `SELECT COUNT(*) FROM enrollments WHERE user_id = $1`, student.ID)
	if enrolled != maxCourses {
		t.Errorf("baris enrollments = %d, seharusnya %d", enrolled, maxCourses)
	}
}

func TestSwapEndpoint_DestinationCourseFull(t *testing.T) {
	a := newAPI(t)
	student := seedStudent(t)
	fromCourse := seedCourse(t, 3, 40)
	toCourse := seedCourse(t, 3, 1) // Kuota hanya 1

	if status, _ := a.enroll(t, student, fromCourse.ID); status != http.StatusCreated {
		t.Fatalf("daftar kelas asal: status = %d, seharusnya 201", status)
	}

	otherStudent := seedStudent(t)
	if status, _ := a.enroll(t, otherStudent, toCourse.ID); status != http.StatusCreated {
		t.Fatalf("penuhi kelas tujuan: status = %d, seharusnya 201", status)
	}

	status, code := a.swap(t, student, fromCourse.ID, toCourse.ID)
	if status != http.StatusConflict || code != "COURSE_FULL" {
		t.Fatalf("swap kelas penuh: status = %d, code = %s, seharusnya 409 COURSE_FULL", status, code)
	}

	enrolledFrom := countRows(t,
		`SELECT COUNT(*) FROM enrollments WHERE user_id = $1 AND course_id = $2`,
		student.ID, fromCourse.ID)
	if enrolledFrom != 1 {
		t.Errorf("mahasiswa harus tetap terdaftar di kelas asal, got: %d", enrolledFrom)
	}

	enrolledTo := countRows(t,
		`SELECT COUNT(*) FROM enrollments WHERE user_id = $1 AND course_id = $2`,
		student.ID, toCourse.ID)
	if enrolledTo != 0 {
		t.Errorf("mahasiswa tidak boleh terdaftar di kelas tujuan, got: %d", enrolledTo)
	}

	fromCount := countRows(t, `SELECT enrolled_count FROM courses WHERE id = $1`, fromCourse.ID)
	if fromCount != 1 {
		t.Errorf("enrolled_count kelas asal = %d, seharusnya tetap 1", fromCount)
	}
	toCount := countRows(t, `SELECT enrolled_count FROM courses WHERE id = $1`, toCourse.ID)
	if toCount != 1 {
		t.Errorf("enrolled_count kelas tujuan = %d, seharusnya tetap 1", toCount)
	}

	swappedEvents := countRows(t,
		`SELECT COUNT(*) FROM outbox WHERE (payload->>'user_id')::INT = $1 AND event_type = $2`,
		student.ID, model.EventEnrollmentSwapped)
	if swappedEvents != 0 {
		t.Errorf("event enrollment.swapped = %d, seharusnya 0 (swap gagal tidak boleh mencatat outbox)", swappedEvents)
	}
}

func TestDropEndpoint_Success(t *testing.T) {
	a := newAPI(t)
	course := seedCourse(t, 3, 40)
	student := seedStudent(t)

	if status, _ := a.enroll(t, student, course.ID); status != http.StatusCreated {
		t.Fatalf("daftar kelas awal: status = %d, seharusnya 201", status)
	}

	status := a.drop(t, student, course.ID)
	if status != http.StatusNoContent {
		t.Fatalf("drop kelas: status = %d, seharusnya 204 No Content", status)
	}

	enrolled := countRows(t,
		`SELECT COUNT(*) FROM enrollments WHERE user_id = $1 AND course_id = $2`,
		student.ID, course.ID)
	if enrolled != 0 {
		t.Errorf("baris enrollment = %d, seharusnya 0 setelah drop", enrolled)
	}

	enrolledCount := countRows(t, `SELECT enrolled_count FROM courses WHERE id = $1`, course.ID)
	if enrolledCount != 0 {
		t.Errorf("enrolled_count = %d, seharusnya 0 setelah drop", enrolledCount)
	}

	droppedEvents := countRows(t,
		`SELECT COUNT(*) FROM outbox WHERE (payload->>'user_id')::INT = $1 AND event_type = $2`,
		student.ID, model.EventEnrollmentDropped)
	if droppedEvents != 1 {
		t.Errorf("event enrollment.dropped = %d, seharusnya 1", droppedEvents)
	}
}

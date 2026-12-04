package contracttest

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"
)

func TestRunReplaysRequestsAndChecksRawAndStructuredResponses(t *testing.T) {
	const structured = `{
		"name":"processed render", "request":{
			"method":"POST", "path":"/render", "headers":{"x-service-token":"contract-token"}, "body":"example"
		}, "expect":{
			"status":201, "jsonHas":["data.html","data.parts.0.kind"], "jsonAbsent":["data.hidden"],
			"jsonEquals":{"data.parts.0.kind":"paragraph"}, "jsonStringContains":{"data.html":["example"]},
			"htmlContainsClasses":["markup"], "htmlContains":["<p"], "htmlNotContains":["<blink"],
			"headerEquals":{"X-Result-Format":"structured"}
		}
	}`
	const opaque = `{
		"name":"binary payload", "request":{"method":"GET","path":"/raw"},
		"expect":{"status":200,"bodyContains":["sample"],"bodyNotContains":["unused"],
		"headerEquals":{"Content-Type":"application/octet-stream"}}
	}`
	dir := t.TempDir()
	for name, fixture := range map[string]string{"render.json": structured, "opaque.json": opaque} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fixture), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := fiber.New()
	app.Post("/render", func(c fiber.Ctx) error {
		if c.Get("X-Service-Token") != Token || string(c.Body()) != "example" {
			return c.SendStatus(http.StatusBadRequest)
		}
		c.Set("X-Result-Format", "structured")
		return c.Status(http.StatusCreated).SendString(`{"data":{"html":"<p class=\"markup\">example</p>","parts":[{"kind":"paragraph"}]}}`)
	})
	app.Get("/raw", func(c fiber.Ctx) error {
		c.Set("Content-Type", "application/octet-stream")
		return c.Send([]byte("sample\x00payload"))
	})
	Run(t, app, dir)
}

func TestRestoreFixtureKeepsBinaryAndNullableColumns(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	const table = "fixture_records"
	const ddl = "CREATE TABLE `fixture_records` (id BIGINT, payload BLOB, label TEXT NULL)"
	columns := []string{"id", "payload", "label"}
	first, second := []byte{0, 0xfe, 0x7f}, []byte{1, 0x80, 0}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT DATABASE()")).
		WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("gorge_search_test_unit"))
	mock.ExpectQuery(regexp.QuoteMeta("SHOW CREATE TABLE `" + table + "`")).
		WillReturnRows(sqlmock.NewRows([]string{"table", "ddl"}).AddRow(table, ddl))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `" + table + "`")).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(1, first, nil).AddRow(2, second, "present")).RowsWillBeClosed()
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE `" + table + "`")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(ddl)).WillReturnResult(sqlmock.NewResult(0, 0))
	insert := regexp.QuoteMeta("INSERT INTO `" + table + "` VALUES (?,?,?)")
	mock.ExpectExec(insert).WithArgs(1, first, nil).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(insert).WithArgs(2, second, "present").WillReturnResult(sqlmock.NewResult(0, 1))
	RestoreFixture(t, db, table)
}

package contracttest

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRestoreFixturePreservesBinaryAndNullValues(t *testing.T) {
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
	const messagesDDL = "CREATE TABLE `messages` (`id` BIGINT NOT NULL, `payload` BLOB)"
	const receiptsDDL = "CREATE TABLE `receipts` (`id` BIGINT NOT NULL)"
	payload := []byte{0, '\r', '\n', 255}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT DATABASE()")).WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow("gorge_integrations_test"))
	mock.ExpectQuery(regexp.QuoteMeta("SHOW CREATE TABLE `messages`")).
		WillReturnRows(sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("messages", messagesDDL))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `messages`")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "payload"}).AddRow(1, payload).AddRow(2, nil)).RowsWillBeClosed()
	mock.ExpectQuery(regexp.QuoteMeta("SHOW CREATE TABLE `receipts`")).
		WillReturnRows(sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("receipts", receiptsDDL))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `receipts`")).
		WillReturnRows(sqlmock.NewRows([]string{"id"})).RowsWillBeClosed()
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE `messages`")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE `receipts`")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(messagesDDL)).WillReturnResult(sqlmock.NewResult(0, 0))
	insert := regexp.QuoteMeta("INSERT INTO `messages` VALUES (?,?)")
	mock.ExpectExec(insert).WithArgs(1, payload).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(insert).WithArgs(2, nil).WillReturnResult(sqlmock.NewResult(2, 1))
	mock.ExpectExec(regexp.QuoteMeta(receiptsDDL)).WillReturnResult(sqlmock.NewResult(0, 0))

	RestoreFixture(t, db, "messages", "receipts")
}

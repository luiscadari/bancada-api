package legacyimport

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/luiscadari/bancada-api/internal/platform/audit"
	"github.com/luiscadari/bancada-api/internal/platform/config"
	"github.com/luiscadari/bancada-api/internal/platform/database"
)

// Run is the import-legacy command. Without --apply it is a dry run: it reads the CSV,
// builds everything and writes the report, without opening the database.
func Run(ctx context.Context, cfg config.Config, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("import-legacy", flag.ContinueOnError)
	fs.SetOutput(stdout)
	dir := fs.String("dir", "", "pasta com Clientes.csv e aparelho.csv (scripts/legacy-export.sh)")
	account := fs.String("account", "", "id da conta de destino (obrigatório com --apply)")
	branch := fs.String("branch", "", "id da filial de destino (obrigatório com --apply)")
	ownerEmail := fs.String("owner-email", "", "e-mail do dono da conta, autor dos registros (obrigatório com --apply)")
	apply := fs.Bool("apply", false, "grava no banco; sem ele, só simula")
	openMonths := fs.Int("open-months", 12, "OS sem saída mais novas que isso entram abertas")
	typeMap := fs.String("type-map", "", "CSV valor_legado,tipo com o tipo de equipamento de cada Aparelho")
	reportDir := fs.String("report", "", "pasta do relatório (padrão: <dir>/report)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("informe --dir")
	}
	if *reportDir == "" {
		*reportDir = filepath.Join(*dir, "report")
	}
	opt := Options{Now: time.Now(), OpenMonths: *openMonths}
	if *apply {
		var missing []string
		var err error
		if opt.AccountID, err = uuid.Parse(*account); err != nil {
			missing = append(missing, "--account")
		}
		if opt.BranchID, err = uuid.Parse(*branch); err != nil {
			missing = append(missing, "--branch")
		}
		if strings.TrimSpace(*ownerEmail) == "" {
			missing = append(missing, "--owner-email")
		}
		if len(missing) > 0 {
			return fmt.Errorf("--apply exige %s válidos", strings.Join(missing, ", "))
		}
		if cfg.DatabaseURL == "" {
			return errors.New("DATABASE_URL é obrigatório com --apply")
		}
	}

	var err error
	if opt.TypeMap, err = LoadTypeMap(*typeMap); err != nil {
		return err
	}
	customers, err := ReadCustomers(filepath.Join(*dir, "Clientes.csv"))
	if err != nil {
		return err
	}
	orders, err := ReadOrders(filepath.Join(*dir, "aparelho.csv"))
	if err != nil {
		return err
	}
	r := Build(customers, orders, opt)

	if !*apply {
		fmt.Fprintln(stdout, "Simulação: nada foi gravado. Use --apply para gravar.")
	} else {
		db, err := database.Open(cfg.DatabaseURL)
		if err != nil {
			return err
		}
		if sqlDB, err := db.DB(); err == nil {
			defer sqlDB.Close()
		}
		if err := audit.Register(db); err != nil {
			return err
		}
		if err := Apply(ctx, db, opt, *ownerEmail, &r); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Importação gravada.")
	}
	if err := r.Report.WriteFiles(*reportDir); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Relatório em %s\n\n%s", *reportDir, r.Report.Text())
	return nil
}

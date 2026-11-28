package privilegetest

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// FixtureTx is the deliberately small SQL surface used by the fixed fixture
// adapter. pgx.Tx satisfies it; keeping it narrow makes SQL shape and rollback
// behavior testable without a PostgreSQL connection.
type FixtureTx interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// PGXFixtureInserter writes only fixed, schema-qualified synthetic fixture
// shapes. It is intended for the setup identity on the disposable database;
// runtime identities never receive this adapter. Every statement executes in
// the transaction owned by SetupManager, so constraints and triggers remain
// enabled and failures roll back the whole fixture.
type PGXFixtureInserter struct{ run *Run }

func NewPGXFixtureInserter(run *Run) (PGXFixtureInserter, error) {
	if run == nil || !validUUID.MatchString(run.ID()) {
		return PGXFixtureInserter{}, errors.New("fixture run is required")
	}
	return PGXFixtureInserter{run: run}, nil
}

var _ FixtureInserter = PGXFixtureInserter{}

func (i PGXFixtureInserter) InsertSyntheticFixture(ctx context.Context, tx pgx.Tx, spec FixtureSpec) (string, error) {
	if i.run == nil || i.run.ID() != spec.RunID || !i.run.owns(spec.Kind, spec.ID) {
		return "", errors.New("fixture is not owned by the active run")
	}
	for _, dep := range spec.Dependencies {
		if !i.run.owns(dep.Kind, dep.ID) {
			return "", errors.New("fixture dependency is not owned by the active run")
		}
	}
	var currentUser, sessionUser string
	if err := tx.QueryRow(ctx, `SELECT current_user, session_user`).Scan(&currentUser, &sessionUser); err != nil || !ValidateFixtureSetupIdentity(currentUser, sessionUser) {
		return "", errors.New("fixture SQL requires the dedicated setup identity")
	}
	return insertFixtureSQL(ctx, tx, spec)
}

func ValidateFixtureSetupIdentity(currentUser, sessionUser string) bool {
	return currentUser == identityUser[Setup] && sessionUser == identityUser[Setup]
}

func insertFixtureSQL(ctx context.Context, tx FixtureTx, spec FixtureSpec) (string, error) {
	if tx == nil || !validUUID.MatchString(spec.RunID) || !validUUID.MatchString(spec.ID) || !knownFixture(spec.Kind) {
		return "", errors.New("synthetic fixture request is invalid")
	}
	deps := make(map[FixtureKind]string, len(spec.Dependencies))
	for _, dep := range spec.Dependencies {
		if !validUUID.MatchString(dep.ID) || !knownFixture(dep.Kind) || deps[dep.Kind] != "" {
			return "", errors.New("synthetic fixture dependencies are invalid")
		}
		deps[dep.Kind] = dep.ID
	}
	expectedDependencies := map[FixtureKind][]FixtureKind{
		FixtureProduct:           {FixtureCategory},
		FixtureVariant:           {FixtureProduct, FixtureMaterial, FixtureColor},
		FixtureAddress:           {FixtureUser},
		FixtureQuote:             {FixtureUser},
		FixtureProposal:          {FixtureQuote, FixtureAdmin},
		FixtureOrder:             {FixtureUser},
		FixtureOrderItem:         {FixtureOrder, FixtureVariant},
		FixturePayment:           {FixtureOrder},
		FixtureAttempt:           {FixturePayment},
		FixtureSpool:             {FixtureMaterial, FixtureColor},
		FixtureProductionJob:     {FixtureOrderItem},
		FixtureProductionRun:     {FixtureProductionJob},
		FixtureQualityInspection: {FixtureProductionRun, FixtureAdmin},
	}
	wantDeps := expectedDependencies[spec.Kind]
	if len(deps) != len(wantDeps) {
		return "", errors.New("synthetic fixture dependency set is not approved")
	}
	for _, kind := range wantDeps {
		if deps[kind] == "" {
			return "", errors.New("synthetic fixture dependency set is incomplete")
		}
	}
	dep := func(kind FixtureKind) (string, error) {
		id := deps[kind]
		if id == "" {
			return "", fmt.Errorf("fixture dependency %s is required", kind)
		}
		return id, nil
	}
	short := strings.ReplaceAll(spec.ID, "-", "")
	var query string
	var args []any
	switch spec.Kind {
	case FixtureUser:
		query = `INSERT INTO public.users(id,email,full_name,status) VALUES($1::uuid,$2,$3,'active')`
		args = []any{spec.ID, "fixture-" + spec.ID + "@example.invalid", "Synthetic customer " + short}
	case FixtureAdmin:
		return "", errors.New("admin fixtures require the guarded one-shot bootstrap and real HTTP MFA journey")
	case FixtureCategory:
		query = `INSERT INTO public.categories(id,name,slug,description) VALUES($1::uuid,$2,$3,$4)`
		args = []any{spec.ID, "Synthetic category " + short, "fixture-category-" + short, "Disposable test category"}
	case FixtureMaterial:
		query = `INSERT INTO public.materials(id,code,name,description) VALUES($1::uuid,$2,$3,$4)`
		args = []any{spec.ID, "T-" + short, "Synthetic PLA " + short, "Disposable test material"}
	case FixtureColor:
		query = `INSERT INTO public.colors(id,slug,name,hex_code) VALUES($1::uuid,$2,$3,'#123456')`
		args = []any{spec.ID, "fixture-color-" + short, "Synthetic color " + short}
	case FixtureProduct:
		category, err := dep(FixtureCategory)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.products(id,category_id,slug,name,description,status,production_type) VALUES($1::uuid,$2::uuid,$3,$4,$5,'active','made_to_order')`
		args = []any{spec.ID, category, "fixture-product-" + short, "Synthetic product " + short, "Disposable synthetic product"}
	case FixtureVariant:
		product, err := dep(FixtureProduct)
		if err != nil {
			return "", err
		}
		material, err := dep(FixtureMaterial)
		if err != nil {
			return "", err
		}
		color, err := dep(FixtureColor)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.product_variants(id,product_id,material_id,color_id,sku,name,price_cents,track_inventory,status) VALUES($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6,1001,false,'active')`
		args = []any{spec.ID, product, material, color, "SKU-" + strings.ToUpper(short), "Synthetic variant " + short}
	case FixtureAddress:
		user, err := dep(FixtureUser)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.addresses(id,user_id,recipient_name,postal_code,street,number,district,city,state_code,country_code) VALUES($1::uuid,$2::uuid,$3,'01000-000','Rua Teste','1','Centro','São Paulo','SP','BR')`
		args = []any{spec.ID, user, "Synthetic recipient " + short}
	case FixtureQuote:
		user, err := dep(FixtureUser)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.quotes(id,quote_number,user_id,customer_name,customer_email,status,requested_quantity,submitted_at) VALUES($1::uuid,$2,$3::uuid,$4,$5,'submitted',1,now())`
		args = []any{spec.ID, "Q-" + strings.ToUpper(short), user, "Synthetic customer " + short, "fixture-" + spec.ID + "@example.invalid"}
	case FixtureProposal:
		quote, err := dep(FixtureQuote)
		if err != nil {
			return "", err
		}
		admin, err := dep(FixtureAdmin)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.quote_proposals(id,quote_id,version,status,final_price_cents,production_lead_time_days,valid_until,created_by) VALUES($1::uuid,$2::uuid,1,'draft',4990,7,now()+interval '7 days',$3::uuid)`
		args = []any{spec.ID, quote, admin}
	case FixtureOrder:
		user, err := dep(FixtureUser)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.orders(id,order_number,user_id,status,customer_name,customer_email,subtotal_cents,total_cents,payment_readiness) VALUES($1::uuid,$2,$3::uuid,'pending_payment',$4,$5,1001,1001,'ready')`
		args = []any{spec.ID, "O-" + strings.ToUpper(short), user, "Synthetic customer " + short, "fixture-" + spec.ID + "@example.invalid"}
	case FixtureOrderItem:
		order, err := dep(FixtureOrder)
		if err != nil {
			return "", err
		}
		variant, err := dep(FixtureVariant)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.order_items(id,order_id,item_type,product_id,product_variant_id,product_name,description_snapshot,sku_snapshot,material_name,color_name,quantity,unit_price_cents) SELECT $1::uuid,$2::uuid,'catalog',p.id,v.id,p.name,'Synthetic fixture item',v.sku,m.name,c.name,1,v.price_cents FROM public.product_variants v JOIN public.products p ON p.id=v.product_id JOIN public.materials m ON m.id=v.material_id JOIN public.colors c ON c.id=v.color_id WHERE v.id=$3::uuid AND v.status='active' AND p.status='active'`
		args = []any{spec.ID, order, variant}
	case FixturePayment:
		order, err := dep(FixtureOrder)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.payments(id,order_id,method,status,amount_cents,currency) VALUES($1::uuid,$2::uuid,'pix','pending',1001,'BRL')`
		args = []any{spec.ID, order}
	case FixtureAttempt:
		payment, err := dep(FixturePayment)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.payment_attempts(id,payment_id,provider,method,idempotency_key,amount_cents) VALUES($1::uuid,$2::uuid,'fixture','pix',$3,4990)`
		args = []any{spec.ID, payment, "fixture-" + spec.ID}
	case FixtureSpool:
		material, err := dep(FixtureMaterial)
		if err != nil {
			return "", err
		}
		color, err := dep(FixtureColor)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.material_spools(id,spool_code,material_id,color_id,manufacturer,status,initial_weight_grams,current_weight_grams,cost_per_kg_cents) VALUES($1::uuid,$2,$3::uuid,$4::uuid,'Synthetic test vendor','available',10000,10000,2500)`
		args = []any{spec.ID, "SPOOL-" + strings.ToUpper(short), material, color}
	case FixturePrinter:
		query = `INSERT INTO public.printers(id,code,name,manufacturer,model,status,build_width_mm,build_depth_mm,build_height_mm) VALUES($1::uuid,$2,$3,'Synthetic','Fixture','available',220,220,250)`
		args = []any{spec.ID, "PR-" + strings.ToUpper(short), "Synthetic printer " + short}
	case FixtureProductionJob:
		item, err := dep(FixtureOrderItem)
		if err != nil {
			return "", err
		}
		var orderID string
		if err := tx.QueryRow(ctx, `SELECT order_id::text FROM public.order_items WHERE id=$1::uuid`, item).Scan(&orderID); err != nil {
			return "", errors.New("production job fixture requires an owned order item")
		}
		var inserted int
		if err := tx.QueryRow(ctx, `SELECT public.create_production_jobs_for_paid_order($1::uuid)`, orderID).Scan(&inserted); err != nil {
			return "", errors.New("production job fixture requires the official settled-order operation")
		}
		var jobID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM public.production_jobs WHERE order_item_id=$1::uuid AND parent_job_id IS NULL`, item).Scan(&jobID); err != nil {
			return "", errors.New("official production job operation did not return an owned job")
		}
		if !validUUID.MatchString(jobID) {
			return "", errors.New("official production job operation returned an invalid ID")
		}
		return jobID, nil
	case FixtureProductionRun:
		job, err := dep(FixtureProductionJob)
		if err != nil {
			return "", err
		}
		query = `INSERT INTO public.production_runs(id,production_job_id,attempt_number,quantity,status,estimated_minutes,estimated_weight_grams) SELECT $1::uuid,pj.id,1,pj.quantity,'queued',30,100 FROM public.production_jobs pj WHERE pj.id=$2::uuid AND pj.status='awaiting_production'`
		args = []any{spec.ID, job}
	case FixtureQualityInspection:
		return "", errors.New("quality inspection fixture must use the authorized production command; direct fixture SQL is prohibited")
	default:
		return "", fmt.Errorf("fixture kind %s requires a domain-specific repository and is not a baseline SQL fixture", spec.Kind)
	}
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return "", fmt.Errorf("insert synthetic %s fixture failed", spec.Kind)
	}
	if tag.RowsAffected() != 1 {
		return "", fmt.Errorf("insert synthetic %s fixture did not satisfy its dependency state", spec.Kind)
	}
	return spec.ID, nil
}

// Ensure a future refactor cannot accidentally route fixture execution
// through a pool without an explicit transaction.
var _ interface {
	Commit(context.Context) error
	Rollback(context.Context) error
} = pgx.Tx(nil)

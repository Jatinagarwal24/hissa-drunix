package contracts

import (
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// ClassificationContract keeps SMA/NPA status as one shared state per loan.
// Each lender reports its own DPD view; the effective classification is the
// worst of all views, recomputed on every report. Because both books read the
// same record, the 2025 Directions' next-working-day sync requirement is met
// in minutes, and a cure (both lenders reporting lower DPD) downgrades it
// automatically.
type ClassificationContract struct {
	contractapi.Contract
}

// ReportDPD records one lender's delinquency view for a loan.
func (c *ClassificationContract) ReportDPD(
	ctx contractapi.TransactionContextInterface,
	loanID string,
	dpd int64,
	asOfDate string,
) (*Classification, error) {
	loan, err := getLoan(ctx, loanID)
	if err != nil {
		return nil, err
	}
	cla, err := getCLA(ctx, loan.CLAID)
	if err != nil {
		return nil, err
	}
	caller, err := requireMSP(ctx, cla.OriginatorMSP, cla.PartnerMSP)
	if err != nil {
		return nil, err
	}
	if dpd < 0 {
		return nil, fmt.Errorf("DPD cannot be negative")
	}

	key, err := makeKey(ctx, typeClass, loanID)
	if err != nil {
		return nil, err
	}
	var cls Classification
	found, err := getJSON(ctx, key, &cls)
	if err != nil {
		return nil, err
	}
	if !found {
		cls = Classification{DocType: typeClass, LoanID: loanID, LenderViews: map[string]LenderView{}, Effective: bucketStandard}
	}
	if cls.LenderViews == nil {
		cls.LenderViews = map[string]LenderView{}
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return nil, err
	}

	previous := cls.Effective
	cls.LenderViews[caller] = LenderView{DPD: dpd, Bucket: bucketForDPD(dpd), AsOfDate: asOfDate}

	// Worst-of rule across all current views.
	effective := bucketStandard
	for _, v := range cls.LenderViews {
		if bucketSeverity[v.Bucket] > bucketSeverity[effective] {
			effective = v.Bucket
		}
	}
	cls.Effective = effective
	cls.UpdatedAt = now
	cls.UpdatedBy = caller

	if err := putJSON(ctx, key, cls); err != nil {
		return nil, err
	}

	if previous != effective {
		if err := emitEvent(ctx, "ClassificationChanged", map[string]any{
			"loanID":    loanID,
			"from":      previous,
			"to":        effective,
			"dpd":       dpd,
			"reportedBy": caller,
			"asOfDate":  asOfDate,
		}); err != nil {
			return nil, err
		}
	}
	return &cls, nil
}

// GetClassification returns the shared classification state for a loan.
func (c *ClassificationContract) GetClassification(ctx contractapi.TransactionContextInterface, loanID string) (*Classification, error) {
	key, err := makeKey(ctx, typeClass, loanID)
	if err != nil {
		return nil, err
	}
	var cls Classification
	found, err := getJSON(ctx, key, &cls)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no classification record for loan %s", loanID)
	}
	return &cls, nil
}

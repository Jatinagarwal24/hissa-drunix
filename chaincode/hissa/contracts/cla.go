package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// CLAContract manages the co-lending arrangement registry. The enforceable
// skeleton of each agreement (parties, ratio, caps) is public channel state;
// commercial terms arrive in the transient map and are stored only in the
// per-pair private data collection, anchored on-channel by their hash.
type CLAContract struct {
	contractapi.Contract
}

// RegisterCLA records a new co-lending master agreement. Caller must be the
// originating RE. Private terms are read from transient key "terms".
func (c *CLAContract) RegisterCLA(
	ctx contractapi.TransactionContextInterface,
	claID string,
	originatorMSP string,
	partnerMSP string,
	escrowMSP string,
	originatorShareBps int64,
	annualRateBps int64,
	servicingFeeBps int64,
	dlgCapBps int64,
	escrowAccountRef string,
) error {
	caller, err := requireMSP(ctx, originatorMSP, partnerMSP)
	if err != nil {
		return err
	}
	if originatorMSP == partnerMSP {
		return fmt.Errorf("originator and partner must be different organisations")
	}
	// RBI 2025: minimum 10% retention by each lender for the life of the loan.
	if originatorShareBps < minRetentionBps || originatorShareBps > bpsDenominator-minRetentionBps {
		return fmt.Errorf("originator share %d bps violates the 10%% minimum retention on both sides", originatorShareBps)
	}
	if annualRateBps <= 0 || annualRateBps > 5000 {
		return fmt.Errorf("annual rate %d bps is outside the sane range (0, 5000]", annualRateBps)
	}
	if servicingFeeBps < 0 || servicingFeeBps >= bpsDenominator {
		return fmt.Errorf("servicing fee %d bps is invalid", servicingFeeBps)
	}
	if dlgCapBps < 0 || dlgCapBps > 500 {
		return fmt.Errorf("DLG cap %d bps exceeds the RBI limit of 5%% (500 bps)", dlgCapBps)
	}

	key, err := makeKey(ctx, typeCLA, claID)
	if err != nil {
		return err
	}
	var existing CLA
	found, err := getJSON(ctx, key, &existing)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("CLA %s already exists", claID)
	}

	now, err := txTimeRFC3339(ctx)
	if err != nil {
		return err
	}

	termsHash := ""
	transient, err := ctx.GetStub().GetTransient()
	if err != nil {
		return fmt.Errorf("failed to read transient map: %w", err)
	}
	if termsBytes, ok := transient["terms"]; ok {
		var terms CLAPrivateTerms
		if err := json.Unmarshal(termsBytes, &terms); err != nil {
			return fmt.Errorf("transient terms are not valid JSON: %w", err)
		}
		terms.CLAID = claID
		stored, err := json.Marshal(terms)
		if err != nil {
			return err
		}
		collection := pairCollection(originatorMSP, partnerMSP)
		if err := ctx.GetStub().PutPrivateData(collection, claID, stored); err != nil {
			return fmt.Errorf("failed to store private terms in %s: %w", collection, err)
		}
		sum := sha256.Sum256(stored)
		termsHash = hex.EncodeToString(sum[:])
	}

	cla := CLA{
		DocType:            typeCLA,
		ID:                 claID,
		OriginatorMSP:      originatorMSP,
		PartnerMSP:         partnerMSP,
		EscrowMSP:          escrowMSP,
		OriginatorShareBps: originatorShareBps,
		AnnualRateBps:      annualRateBps,
		ServicingFeeBps:    servicingFeeBps,
		DLGCapBps:          dlgCapBps,
		EscrowAccountRef:   escrowAccountRef,
		WaterfallOrder:     []string{compFees, compInterest, compPrincipal},
		Status:             statusActive,
		TermsHash:          termsHash,
		CreatedAt:          now,
	}
	if err := putJSON(ctx, key, cla); err != nil {
		return err
	}
	return emitEvent(ctx, "CLARegistered", map[string]any{
		"claID":         claID,
		"originatorMSP": originatorMSP,
		"partnerMSP":    partnerMSP,
		"registeredBy":  caller,
	})
}

// GetCLA returns the public part of a CLA.
func (c *CLAContract) GetCLA(ctx contractapi.TransactionContextInterface, claID string) (*CLA, error) {
	return getCLA(ctx, claID)
}

// GetPrivateTerms returns the commercial terms from the per-pair collection.
// Only peers of the two lenders (and the escrow bank if in the policy) hold
// this data; others get a not-found error from the ledger itself.
func (c *CLAContract) GetPrivateTerms(ctx contractapi.TransactionContextInterface, claID string) (*CLAPrivateTerms, error) {
	cla, err := getCLA(ctx, claID)
	if err != nil {
		return nil, err
	}
	if _, err := requireMSP(ctx, cla.OriginatorMSP, cla.PartnerMSP, cla.EscrowMSP); err != nil {
		return nil, err
	}
	collection := pairCollection(cla.OriginatorMSP, cla.PartnerMSP)
	data, err := ctx.GetStub().GetPrivateData(collection, claID)
	if err != nil {
		return nil, fmt.Errorf("failed to read private terms from %s: %w", collection, err)
	}
	if data == nil {
		return nil, fmt.Errorf("no private terms recorded for CLA %s", claID)
	}
	var terms CLAPrivateTerms
	if err := json.Unmarshal(data, &terms); err != nil {
		return nil, err
	}
	return &terms, nil
}

// ListCLAs returns every registered CLA (supervisory / demo query).
func (c *CLAContract) ListCLAs(ctx contractapi.TransactionContextInterface) ([]*CLA, error) {
	iter, err := ctx.GetStub().GetStateByPartialCompositeKey(typeCLA, []string{})
	if err != nil {
		return nil, err
	}
	defer iter.Close()
	var out []*CLA
	for iter.HasNext() {
		kv, err := iter.Next()
		if err != nil {
			return nil, err
		}
		var cla CLA
		if err := json.Unmarshal(kv.Value, &cla); err != nil {
			return nil, err
		}
		out = append(out, &cla)
	}
	return out, nil
}

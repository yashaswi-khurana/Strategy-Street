"""Tests for SS-054 F&O instrument master, resolution and margin model."""

from __future__ import annotations

from datetime import date
from decimal import Decimal

import pytest

from backtest.fno import (
    ContractMaster,
    DerivativeContract,
    DerivativeError,
    InsufficientMargin,
    MarginModel,
    affordable_lots,
    floor_quantity,
    parse_instruments,
    round_to_lot,
    round_to_tick,
)
from costs import Segment, load_cost_config

RECORDS = [
    {
        "instrument_key": "NSE_FO|NIFTY25JANFUT",
        "underlying_symbol": "NIFTY",
        "expiry": "2025-01-30",
        "instrument_type": "FUT",
        "lot_size": 50,
        "tick_size": "0.05",
    },
    {
        "instrument_key": "NSE_FO|NIFTY25JAN20000CE",
        "underlying_symbol": "NIFTY",
        "expiry": "2025-01-30",
        "instrument_type": "CE",
        "strike_price": "20000",
        "lot_size": 50,
        "tick_size": "0.05",
    },
    {
        "instrument_key": "NSE_FO|NIFTY25JAN20000PE",
        "underlying_symbol": "NIFTY",
        "expiry": "2025-01-30",
        "instrument_type": "PE",
        "strike_price": "20000",
        "lot_size": 50,
        "tick_size": "0.05",
    },
    {
        "instrument_key": "NSE_EQ|INE002A01018",
        "trading_symbol": "RELIANCE",
        "instrument_type": "EQ",
        "lot_size": 1,
    },
]


def _master() -> ContractMaster:
    return ContractMaster.from_records(RECORDS)


def test_parse_ignores_equity_and_resolves_futures() -> None:
    contracts = parse_instruments(RECORDS)
    assert len(contracts) == 3
    contract = _master().resolve("NIFTY", expiry=date(2025, 1, 30))
    assert contract.kind == "FUT"
    assert contract.lot_size == 50
    assert contract.segment is Segment.FNO_FUTURES_INTRADAY


def test_resolve_options_by_expiry_strike_and_type() -> None:
    master = _master()
    call = master.resolve(
        "nifty",
        expiry=date(2025, 1, 30),
        strike=Decimal("20000"),
        option_type="CE",
    )
    put = master.resolve(
        "NIFTY",
        expiry=date(2025, 1, 30),
        strike=Decimal("20000"),
        option_type="PE",
    )
    assert call.kind == "CE" and put.kind == "PE"
    assert call.segment is Segment.FNO_OPTIONS_INTRADAY
    assert master.expiries("NIFTY") == (date(2025, 1, 30),)


def test_unresolved_contract_raises() -> None:
    with pytest.raises(DerivativeError):
        _master().resolve(
            "NIFTY",
            expiry=date(2025, 1, 30),
            strike=Decimal("21000"),
            option_type="CE",
        )
    with pytest.raises(DerivativeError):
        _master().resolve("BANKNIFTY")


def test_lot_and_tick_rounding() -> None:
    assert round_to_lot(127, 50) == 100
    assert round_to_lot(49, 50) == 0
    assert floor_quantity(Decimal("126.9"), 50) == 100
    assert round_to_tick(Decimal("100.07"), Decimal("0.05")) == Decimal("100.05")


def test_futures_margin_math() -> None:
    contract = _master().resolve("NIFTY", expiry=date(2025, 1, 30))
    model = MarginModel(futures_margin_pct=Decimal("0.12"))
    margin = model.required_margin(
        contract, quantity=2, price=Decimal("20000")
    )
    # 2 lots x 50 x 20,000 = 2,000,000 notional; 12% = 240,000.
    assert margin == Decimal("240000.00")
    assert float(model.leverage(contract)) == pytest.approx(8.3333, rel=1e-3)


def test_options_margin_uses_underlying_risk_not_just_premium() -> None:
    contract = _master().resolve(
        "NIFTY",
        expiry=date(2025, 1, 30),
        strike=Decimal("20000"),
        option_type="CE",
    )
    model = MarginModel(options_margin_pct=Decimal("0.10"))
    margin = model.required_margin(
        contract,
        quantity=1,
        price=Decimal("100"),
        underlying_price=Decimal("20000"),
    )
    # Premium 5,000 vs 10% of 1,000,000 underlying = 100,000.
    assert margin == Decimal("100000.00")


def test_margin_enforcement_and_affordability() -> None:
    contract = _master().resolve("NIFTY", expiry=date(2025, 1, 30))
    model = MarginModel(futures_margin_pct=Decimal("0.12"))
    with pytest.raises(InsufficientMargin):
        model.enforce(
            contract,
            quantity=5,
            price=Decimal("20000"),
            available_capital=Decimal("100000"),
        )
    qty = affordable_lots(
        contract,
        price=Decimal("20000"),
        available_capital=Decimal("200000"),
        margin_model=model,
    )
    assert qty == 50


def test_fno_cost_segments_are_configured() -> None:
    config = load_cost_config()
    futures = config.for_segment(Segment.FNO_FUTURES_INTRADAY)
    options = config.for_segment(Segment.FNO_OPTIONS_INTRADAY)
    assert futures.exchange_txn_pct > 0
    assert options.stt_sell_pct > 0
    assert options.gst_pct == Decimal("0.18")


def test_contract_validation_rejects_bad_options() -> None:
    with pytest.raises(DerivativeError):
        DerivativeContract(
            instrument_key="x",
            underlying="NIFTY",
            expiry=date(2025, 1, 30),
            kind="CE",
            lot_size=50,
            tick_size=Decimal("0.05"),
        )

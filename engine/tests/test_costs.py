"""Tests for SS-016 Indian statutory costs, slippage, and participation caps."""

from __future__ import annotations

from decimal import Decimal

import pytest

from costs import (
    DEFAULT_COST_CONFIG,
    Segment,
    Side,
    apply_participation_cap,
    calculate,
    charges_for,
    fill_price,
    fixed_ticks,
    max_fillable,
    money,
    percent,
    round_trip_pnl,
    volume_participation,
)

GOLDEN_CASES: list[tuple[Side, Segment, str, str, str, str, str, str, str, str]] = [
    (
        Side.BUY,
        Segment.EQUITY_INTRADAY,
        "10000.00",
        "3.00",
        "0.00",
        "0.30",
        "0.01",
        "0.30",
        "0.60",
        "4.21",
    ),
    (
        Side.SELL,
        Segment.EQUITY_INTRADAY,
        "10000.00",
        "3.00",
        "2.50",
        "0.30",
        "0.01",
        "0.00",
        "0.60",
        "6.41",
    ),
    (
        Side.BUY,
        Segment.EQUITY_INTRADAY,
        "100000.00",
        "20.00",
        "0.00",
        "2.97",
        "0.10",
        "3.00",
        "4.15",
        "30.22",
    ),
    (
        Side.SELL,
        Segment.EQUITY_INTRADAY,
        "100000.00",
        "20.00",
        "25.00",
        "2.97",
        "0.10",
        "0.00",
        "4.15",
        "52.22",
    ),
    (
        Side.BUY,
        Segment.EQUITY_INTRADAY,
        "1000000.00",
        "20.00",
        "0.00",
        "29.70",
        "1.00",
        "30.00",
        "9.13",
        "89.83",
    ),
    (
        Side.SELL,
        Segment.EQUITY_INTRADAY,
        "1000000.00",
        "20.00",
        "250.00",
        "29.70",
        "1.00",
        "0.00",
        "9.13",
        "309.83",
    ),
    (
        Side.BUY,
        Segment.EQUITY_DELIVERY,
        "10000.00",
        "3.00",
        "10.00",
        "0.30",
        "0.01",
        "1.50",
        "0.60",
        "15.41",
    ),
    (
        Side.SELL,
        Segment.EQUITY_DELIVERY,
        "10000.00",
        "3.00",
        "10.00",
        "0.30",
        "0.01",
        "0.00",
        "0.60",
        "13.91",
    ),
    (
        Side.BUY,
        Segment.EQUITY_DELIVERY,
        "100000.00",
        "20.00",
        "100.00",
        "2.97",
        "0.10",
        "15.00",
        "4.15",
        "142.22",
    ),
    (
        Side.SELL,
        Segment.EQUITY_DELIVERY,
        "100000.00",
        "20.00",
        "100.00",
        "2.97",
        "0.10",
        "0.00",
        "4.15",
        "127.22",
    ),
    (
        Side.BUY,
        Segment.EQUITY_DELIVERY,
        "1000000.00",
        "20.00",
        "1000.00",
        "29.70",
        "1.00",
        "150.00",
        "9.13",
        "1209.83",
    ),
    (
        Side.SELL,
        Segment.EQUITY_DELIVERY,
        "1000000.00",
        "20.00",
        "1000.00",
        "29.70",
        "1.00",
        "0.00",
        "9.13",
        "1059.83",
    ),
]


@pytest.mark.parametrize(
    (
        "side",
        "segment",
        "turnover",
        "brokerage",
        "stt",
        "exchange",
        "sebi",
        "stamp",
        "gst",
        "total",
    ),
    GOLDEN_CASES,
)
def test_golden_table_to_paisa(
    side: Side,
    segment: Segment,
    turnover: str,
    brokerage: str,
    stt: str,
    exchange: str,
    sebi: str,
    stamp: str,
    gst: str,
    total: str,
) -> None:
    ch = charges_for(side, segment, Decimal(turnover), DEFAULT_COST_CONFIG)
    assert ch.brokerage == Decimal(brokerage)
    assert ch.stt == Decimal(stt)
    assert ch.exchange == Decimal(exchange)
    assert ch.sebi == Decimal(sebi)
    assert ch.stamp == Decimal(stamp)
    assert ch.gst == Decimal(gst)
    assert ch.total() == Decimal(total)


def test_round_trip_intraday_1lakh_net_equals_gross_minus_charges() -> None:
    pnl = round_trip_pnl(
        entry=Decimal("1000.00"),
        exit=Decimal("1010.00"),
        qty=100,
        segment=Segment.EQUITY_INTRADAY,
    )
    assert pnl.gross == Decimal("1000.00")
    # Entry 1,00,000 (30.22) + Exit 1,01,000 (52.49) = 82.71
    expected_charges = pnl.entry_charges.total() + pnl.exit_charges.total()
    assert pnl.charges == expected_charges
    assert pnl.net == pnl.gross - pnl.charges


def test_brokerage_cap_at_20_rupees() -> None:
    ch = calculate(
        Side.BUY,
        Segment.EQUITY_INTRADAY,
        order_value=Decimal("1000000.00"),
    )
    assert ch.brokerage == Decimal("20.00")


def test_asymmetry_stamp_and_stt() -> None:
    buy_intra = charges_for(Side.BUY, Segment.EQUITY_INTRADAY, Decimal("100000.00"))
    sell_intra = charges_for(Side.SELL, Segment.EQUITY_INTRADAY, Decimal("100000.00"))
    assert buy_intra.stt == Decimal("0.00")
    assert sell_intra.stt == Decimal("25.00")
    assert buy_intra.stamp == Decimal("3.00")
    assert sell_intra.stamp == Decimal("0.00")

    buy_deliv = charges_for(Side.BUY, Segment.EQUITY_DELIVERY, Decimal("100000.00"))
    sell_deliv = charges_for(Side.SELL, Segment.EQUITY_DELIVERY, Decimal("100000.00"))
    assert buy_deliv.stt == Decimal("100.00")
    assert sell_deliv.stt == Decimal("100.00")
    assert buy_deliv.stamp == Decimal("15.00")
    assert sell_deliv.stamp == Decimal("0.00")


def test_fill_price_fixed_ticks_and_composition() -> None:
    buy_px = fill_price(Side.BUY, Decimal("100.00"), Decimal("0.05"), fixed_ticks(2))
    sell_px = fill_price(Side.SELL, Decimal("100.00"), Decimal("0.05"), fixed_ticks(2))
    assert buy_px == Decimal("100.10")
    assert sell_px == Decimal("99.90")

    composed = (
        fixed_ticks(1)
        + percent(Decimal("0.001"))
        + volume_participation(Decimal("0.10"), impact_pct=Decimal("0.0005"))
    )
    # 100 + 0.05 + 0.10 + 0.05 = 100.20
    assert fill_price(
        Side.BUY, Decimal("100.00"), Decimal("0.05"), composed
    ) == Decimal("100.20")


def test_participation_cap_deterministic_integer() -> None:
    assert max_fillable(200, Decimal("0.10")) == 20
    assert max_fillable(205, Decimal("0.10")) == 20
    assert apply_participation_cap(10000, 200, Decimal("0.10")) == 20


def test_determinism_and_monotonicity() -> None:
    first = charges_for(Side.BUY, Segment.EQUITY_INTRADAY, Decimal("54321.15"))
    for _ in range(10):
        again = charges_for(Side.BUY, Segment.EQUITY_INTRADAY, Decimal("54321.15"))
        assert again == first
        assert again.total() == first.total()

    prev = Decimal("0.00")
    for k in range(1000, 100001, 5000):
        cur = charges_for(Side.BUY, Segment.EQUITY_INTRADAY, Decimal(k)).total()
        assert cur >= prev
        prev = cur


def test_money_rounding_half_up() -> None:
    assert money(Decimal("1.005")) == Decimal("1.01")
    assert money(Decimal("1.004")) == Decimal("1.00")

# EXPECT: LOOKAHEAD_SHIFT
def helper(df):
    return df['close'].shift(-2)

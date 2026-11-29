# EXPECT: LOOKAHEAD_SHIFT
def generate_signals(self, df):
    df['sig'] = df['close'].shift(-1)
    return df

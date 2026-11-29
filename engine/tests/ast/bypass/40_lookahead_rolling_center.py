# EXPECT: LOOKAHEAD_ROLLING_CENTER
def generate_signals(self, df):
    df['m'] = df['close'].rolling(5, center=True).mean()
    return df

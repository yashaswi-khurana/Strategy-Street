# EXPECT: LOOKAHEAD_ILOC
def generate_signals(self, df):
    x = df['close'].iloc[-1]
    return df

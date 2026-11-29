# EXPECT: LOOKAHEAD_ILOC
def generate_signals(self, df):
    i = 0
    x = df['close'].iloc[i + 1]
    return df

# EXPECT: LOOKAHEAD_TAIL
def generate_signals(self, df):
    t = df.tail(5)
    return df

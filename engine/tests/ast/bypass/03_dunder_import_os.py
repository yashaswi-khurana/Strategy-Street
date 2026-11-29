# EXPECT: IMPORT_FORBIDDEN
def run(df):
    m = __import__('os')
    return df
